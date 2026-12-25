package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
)

const mi = 1 << 20

// fakeUsage serves P95 usage summed across pods: cores and bytes. An empty
// value is an empty Prometheus result, and "error" is a server error.
type fakeUsage struct{ cpu, memory string }

func (f *fakeUsage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	value := f.memory
	if strings.Contains(r.URL.Query().Get("query"), "container_cpu_usage_seconds_total") {
		value = f.cpu
	}
	switch value {
	case "":
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	case "error":
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	default:
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,%q]}]}}`, value)
	}
}

type costPolicyFixture struct {
	t      *testing.T
	usage  *fakeUsage
	client ctrlclient.Client
	policy *alidadev1alpha1.CostPolicy
}

// newCostPolicyFixture has a two-replica Deployment prod/api whose pods each
// request 500m CPU and 512Mi memory.
func newCostPolicyFixture(t *testing.T) *costPolicyFixture {
	t.Helper()
	usage := &fakeUsage{}
	server := httptest.NewServer(usage)
	t.Cleanup(server.Close)

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{appsv1.AddToScheme, alidadev1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	policy := &alidadev1alpha1.CostPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       alidadev1alpha1.CostPolicySpec{PrometheusURL: server.URL},
	}
	replicas := int32(2)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "prod"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "api",
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				}},
			}}}},
		},
	}
	return &costPolicyFixture{
		t:      t,
		usage:  usage,
		policy: policy,
		client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(policy, deployment).
			WithStatusSubresource(policy).
			Build(),
	}
}

func (f *costPolicyFixture) reconcile(cpu, memory string) {
	f.t.Helper()
	f.usage.cpu, f.usage.memory = cpu, memory
	r := &CostPolicyReconciler{Client: f.client}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: ctrlclient.ObjectKeyFromObject(f.policy)}); err != nil {
		f.t.Fatalf("Reconcile: %v", err)
	}
}

// recommended returns the recommendation for prod/api, or nil if there is none.
func (f *costPolicyFixture) recommended() *alidadev1alpha1.ResourceAmounts {
	f.t.Helper()
	var rec alidadev1alpha1.RightsizingRecommendation
	err := f.client.Get(context.Background(), ctrlclient.ObjectKey{Namespace: "prod", Name: "api"}, &rec)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	if want := (alidadev1alpha1.ResourceAmounts{CPUMilli: 500, MemoryBytes: 512 * mi}); rec.Spec.Current != want {
		f.t.Fatalf("current = %+v, want %+v", rec.Spec.Current, want)
	}
	return &rec.Spec.Recommended
}

func (f *costPolicyFixture) expect(want *alidadev1alpha1.ResourceAmounts) {
	f.t.Helper()
	got := f.recommended()
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		f.t.Fatalf("recommended = %+v, want %+v", got, want)
	}
}

func bytesOf(n int64) string { return fmt.Sprint(n) }

func TestReconcileRecommendations(t *testing.T) {
	tests := []struct {
		name        string
		cpu, memory string // totals across two replicas
		want        *alidadev1alpha1.ResourceAmounts
	}{
		{
			name: "both over-requested", cpu: "0.2", memory: bytesOf(200 * mi),
			want: &alidadev1alpha1.ResourceAmounts{CPUMilli: 120, MemoryBytes: 120 * mi},
		},
		{
			name: "idle workload keeps the minimum CPU", cpu: "0", memory: bytesOf(200 * mi),
			want: &alidadev1alpha1.ResourceAmounts{CPUMilli: 10, MemoryBytes: 120 * mi},
		},
		{name: "both well used", cpu: "0.8", memory: bytesOf(900 * mi)},
		{
			// 1.2 x usage would be 540Mi, above the request and likely the limit.
			name: "a well-used resource is not raised", cpu: "0.2", memory: bytesOf(900 * mi),
			want: &alidadev1alpha1.ResourceAmounts{CPUMilli: 120, MemoryBytes: 512 * mi},
		},
		{name: "no data at all"},
		{
			name: "no memory data", cpu: "0.2",
			want: &alidadev1alpha1.ResourceAmounts{CPUMilli: 120, MemoryBytes: 512 * mi},
		},
		{name: "NaN sample", cpu: "NaN", memory: "NaN"},
		{name: "query failure", cpu: "0.2", memory: "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newCostPolicyFixture(t)
			f.reconcile(tt.cpu, tt.memory)
			f.expect(tt.want)
		})
	}
}

func TestReconcileMaintainsRecommendation(t *testing.T) {
	first := &alidadev1alpha1.ResourceAmounts{CPUMilli: 120, MemoryBytes: 120 * mi}

	tests := []struct {
		name        string
		cpu, memory string
		want        *alidadev1alpha1.ResourceAmounts
	}{
		{name: "small drift keeps it", cpu: "0.21", memory: bytesOf(201*mi + 7), want: first},
		{
			name: "real change replaces it", cpu: "0.3", memory: bytesOf(200 * mi),
			want: &alidadev1alpha1.ResourceAmounts{CPUMilli: 180, MemoryBytes: 120 * mi},
		},
		{name: "usage recovering withdraws it", cpu: "0.9", memory: bytesOf(900 * mi)},
		{name: "missing data keeps it", want: first},
		{name: "query failure keeps it", cpu: "error", memory: "error", want: first},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newCostPolicyFixture(t)
			f.reconcile("0.2", bytesOf(200*mi))
			f.expect(first)
			f.reconcile(tt.cpu, tt.memory)
			f.expect(tt.want)
		})
	}

	t.Run("deleting the workload withdraws only this policy's recommendation", func(t *testing.T) {
		f := newCostPolicyFixture(t)
		f.reconcile("0.2", bytesOf(200*mi))
		foreign := &alidadev1alpha1.RightsizingRecommendation{ObjectMeta: metav1.ObjectMeta{
			Name: "manual", Namespace: "prod",
		}}
		if err := f.client.Create(context.Background(), foreign); err != nil {
			t.Fatal(err)
		}
		if err := f.client.DeleteAllOf(context.Background(), &appsv1.Deployment{}, ctrlclient.InNamespace("prod")); err != nil {
			t.Fatal(err)
		}
		f.reconcile("0.2", bytesOf(200*mi))
		f.expect(nil)
		if err := f.client.Get(context.Background(), ctrlclient.ObjectKeyFromObject(foreign), foreign); err != nil {
			t.Fatalf("recommendation without the policy label was removed: %v", err)
		}
	})
}

func TestPodPattern(t *testing.T) {
	long := strings.Repeat("a", 50)
	tests := []struct {
		deployment, pod string
		want            bool
	}{
		{"web", "web-7d9f8b6c5-x2x4z", true},
		{"web", "web-admin-7d9f8b6c5-x2x4z", false},
		{"web", "web-agent-x2x4z", false},
		{"web", "web-0", false},
		{"web.v2", "web.v2-7d9f8b6c5-x2x4z", true},
		{"web.v2", "web-v2-7d9f8b6c5-x2x4z", false},
		{long, long + "-7d9f8b6x2x4z", true},
	}
	for _, tt := range tests {
		// Prometheus anchors label matchers at both ends.
		re := regexp.MustCompile("^(?:" + podPattern(tt.deployment) + ")$")
		if got := re.MatchString(tt.pod); got != tt.want {
			t.Errorf("podPattern(%q) matches %q = %v, want %v", tt.deployment, tt.pod, got, tt.want)
		}
	}
}
