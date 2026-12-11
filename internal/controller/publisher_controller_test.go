package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
	"github.com/blakeridgway/alidade/internal/publisher"
)

type fakePublisherClient struct {
	file   forgejo.File
	branch string
	put    bool
	pull   forgejo.PullRequest
}

func (f *fakePublisherClient) Archive(context.Context, string) ([]byte, error) {
	return nil, errors.New("archive not expected")
}

func (f *fakePublisherClient) GetFile(context.Context, string, string) (forgejo.File, error) {
	return f.file, nil
}

func (f *fakePublisherClient) EnsureBranch(_ context.Context, name, _ string) error {
	f.branch = name
	return nil
}

func (f *fakePublisherClient) PutFile(context.Context, string, string, string, []byte, string) error {
	f.put = true
	return nil
}

func (f *fakePublisherClient) CreatePullRequest(context.Context, string, string, string, string) (forgejo.PullRequest, error) {
	return f.pull, nil
}

func publisherTestObjects(dryRun bool, managedByHelm bool) (*alidadev1alpha1.CostPolicy, *alidadev1alpha1.RightsizingRecommendation, *appsv1.Deployment) {
	policy := &alidadev1alpha1.CostPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: alidadev1alpha1.CostPolicySpec{
			DryRun: dryRun,
			GitOps: alidadev1alpha1.GitOpsTarget{
				Provider:       "forgejo",
				URL:            "https://forgejo.example",
				Repository:     "owner/repo",
				Branch:         "main",
				Path:           "clusters/prod",
				TokenSecret:    "forgejo",
				TokenSecretKey: "token",
			},
		},
	}

	rec := &alidadev1alpha1.RightsizingRecommendation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api",
			Namespace: "prod",
			Labels:    map[string]string{PolicyLabel: "default"},
		},
		Spec: alidadev1alpha1.RightsizingRecommendationSpec{
			Target: alidadev1alpha1.WorkloadRef{Kind: "Deployment", Namespace: "prod", Name: "api"},
			Current: alidadev1alpha1.ResourceAmounts{
				CPUMilli:    500,
				MemoryBytes: 512 * 1024 * 1024,
			},
			Recommended: alidadev1alpha1.ResourceAmounts{
				CPUMilli:    120,
				MemoryBytes: 256 * 1024 * 1024,
			},
		},
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "api",
			Namespace:   "prod",
			Annotations: map[string]string{publisher.ManifestPathAnnotation: "clusters/prod/apps.yaml"},
		},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name: "api",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
						},
					}},
				},
			},
		},
	}
	if managedByHelm {
		deployment.Labels = map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	}
	return policy, rec, deployment
}

func newPublisherTestReconciler(t *testing.T, objects ...ctrlclient.Object) (*PublisherReconciler, *fakePublisherClient, ctrlclient.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := alidadev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	k8s := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(&alidadev1alpha1.RightsizingRecommendation{}).
		Build()

	fakeForgejo := &fakePublisherClient{
		file: forgejo.File{SHA: "abc", Content: []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
spec:
  template:
    spec:
      containers:
        - name: api
          resources:
            requests:
              cpu: 500m
              memory: 512Mi
`)},
		pull: forgejo.PullRequest{Number: 12, URL: "https://forgejo.example/owner/repo/pulls/12"},
	}

	r := &PublisherReconciler{
		Client:          k8s,
		SecretNamespace: "alidade-system",
		Now: func() time.Time {
			return time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
		},
		ClientFactory: func(string, string, string) (publisher.Client, error) {
			return fakeForgejo, nil
		},
	}
	return r, fakeForgejo, k8s
}

func TestPublisherDryRunDoesNotWrite(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(true, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch != "" || fakeForgejo.put {
		t.Fatal("dry-run performed a repository write")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "DryRun" {
		t.Fatalf("phase = %q, want DryRun", got.Status.Phase)
	}
}

func TestPublisherCreatesPullRequest(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch == "" || !fakeForgejo.put {
		t.Fatal("publisher did not create a branch and commit")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "PRCreated" {
		t.Fatalf("phase = %q, want PRCreated", got.Status.Phase)
	}
	if got.Status.PRURL != "https://forgejo.example/owner/repo/pulls/12" {
		t.Fatalf("PRURL = %q", got.Status.PRURL)
	}
}

func TestPublisherSkipsHelmManaged(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, true)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch != "" {
		t.Fatal("Helm-managed workload should not be published")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "HelmManaged" {
		t.Fatalf("phase = %q, want HelmManaged", got.Status.Phase)
	}
}

func requestFor(rec *alidadev1alpha1.RightsizingRecommendation) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Namespace: rec.Namespace, Name: rec.Name}}
}
