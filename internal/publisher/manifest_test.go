package publisher

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

func testRecommendation() *alidadev1alpha1.RightsizingRecommendation {
	return &alidadev1alpha1.RightsizingRecommendation{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "prod"},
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
}

func testLiveDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "prod"},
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
}

func TestRenderPatchesOnlyTargetDocument(t *testing.T) {
	manifest := []byte(`apiVersion: v1
kind: Service
metadata:
  name: api
  namespace: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
  annotations:
    alidade.ridgwaysystems.org/manifest-path: clusters/prod/apps.yaml
spec:
  template:
    spec:
      containers:
        - name: api
          resources:
            requests:
              cpu: 500m
              memory: 512Mi
            limits:
              memory: 1Gi
`)

	got, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	output := string(got)

	for _, want := range []string{
		"kind: Service",
		"cpu: 120m",
		"memory: 256Mi",
		"memory: 1Gi",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	if strings.Count(output, "kind: Deployment") != 1 {
		t.Errorf("expected one Deployment document:\n%s", output)
	}
}

func TestRenderChangesOnlyRequestValues(t *testing.T) {
	// Everything here used to be lost or rewritten: comments and blank lines,
	// compact lists, a commented separator, and "---" inside a block scalar.
	const manifest = `# Owned by the platform team.
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: notes
data:
  text: |
    one
    ---
    two

--- # workload
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
  annotations:
    runbook: |
      first
      ---
      second

spec:
  template:
    spec:
      containers:
      - name: api   # main
        resources:
          requests: {cpu: "500m", memory: 512Mi}  # tuned by hand
          limits:
            memory: 1Gi

---
apiVersion: v1
kind: Service
metadata:
    name: api
`
	want := strings.NewReplacer(`"500m"`, `"120m"`, "512Mi", "256Mi").Replace(manifest)

	got, err := Render([]byte(manifest), testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if string(got) != want {
		t.Fatalf("Render =\n%s\nwant\n%s", got, want)
	}

	again, err := Render(got, testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("second Render: %v", err)
	}
	if string(again) != want {
		t.Fatalf("Render is not idempotent:\n%s", again)
	}
}

func TestRenderKeepsEqualQuantitiesAsWritten(t *testing.T) {
	manifest := []byte(`apiVersion: apps/v1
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
              cpu: 0.12
              memory: 0.25Gi
`)
	got, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if string(got) != string(manifest) {
		t.Fatalf("equal quantities were rewritten:\n%s", got)
	}
}

func TestRenderSplitsRequestsAcrossContainers(t *testing.T) {
	container := func(name, cpu, memory string) corev1.Container {
		requests := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}
		if memory != "" {
			requests[corev1.ResourceMemory] = resource.MustParse(memory)
		}
		return corev1.Container{Name: name, Resources: corev1.ResourceRequirements{Requests: requests}}
	}
	live := testLiveDeployment()
	// CPU is already below the 1000m the recommendation was computed from.
	live.Spec.Template.Spec.Containers = []corev1.Container{
		container("app", "200m", "8Gi"),
		container("proxy", "100m", ""),
	}
	rec := testRecommendation()
	rec.Spec.Current = alidadev1alpha1.ResourceAmounts{CPUMilli: 1000, MemoryBytes: 8 << 30}
	rec.Spec.Recommended = alidadev1alpha1.ResourceAmounts{CPUMilli: 100, MemoryBytes: 4 << 30}

	got, err := Render([]byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
spec:
  template:
    spec:
      containers:
        - name: app
          resources:
            requests:
              cpu: 200m
              memory: 8Gi
        - name: proxy
          resources:
            requests:
              cpu: 100m
`), live, rec)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	output := string(got)
	// Each container gets 10m and the other 80m splits 190:90, rounded down so
	// the total never exceeds 100m. 8Gi x 4Gi overflows int64. The proxy requests
	// no memory and must not gain any.
	for _, want := range []string{"cpu: 64m", "cpu: 35m", "memory: 4Gi"} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	if n := strings.Count(output, "memory:"); n != 1 {
		t.Errorf("found %d memory requests, want 1:\n%s", n, output)
	}
}

func TestCPUShareKeepsMinimum(t *testing.T) {
	tests := []struct {
		name        string
		live        []int64 // CPU request of each container, in millicores
		recommended int64   // 0 means the lowest total the operator recommends
		wantMin     int64
		want        []int64
	}{
		{name: "idle single container", live: []int64{500}, wantMin: 10, want: []int64{10}},
		{name: "idle app with small sidecar", live: []int64{500, 10}, wantMin: 20, want: []int64{10, 10}},
		{name: "busy app with small sidecar", live: []int64{1000, 10}, recommended: 360, wantMin: 20, want: []int64{350, 10}},
		{name: "request already below the minimum", live: []int64{500, 4, 0}, wantMin: 14, want: []int64{10, 4, 0}},
		{name: "every request below the minimum", live: []int64{5}, wantMin: 5, want: []int64{5}},
		{name: "recommendation below the minimum", live: []int64{300, 100}, recommended: 8, wantMin: 20, want: []int64{6, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			live := testLiveDeployment()
			live.Spec.Template.Spec.Containers = nil
			for _, milli := range tt.live {
				live.Spec.Template.Spec.Containers = append(live.Spec.Template.Spec.Containers, corev1.Container{
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU: *resource.NewMilliQuantity(milli, resource.DecimalSI),
					}},
				})
			}
			total, _ := DeploymentRequests(live)
			minTotal := MinCPURequest(live)
			if minTotal != tt.wantMin {
				t.Fatalf("MinCPURequest = %d, want %d", minTotal, tt.wantMin)
			}
			recommended := tt.recommended
			if recommended == 0 {
				recommended = minTotal
			}
			for i, milli := range tt.live {
				if got := cpuShare(milli, recommended, total, minTotal); got != tt.want[i] {
					t.Errorf("container %d: cpuShare = %d, want %d", i, got, tt.want[i])
				}
			}
		})
	}
}

func TestRenderRefusesUnsafeManifests(t *testing.T) {
	const header = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n  namespace: prod\n"
	tests := map[string]struct{ manifest, want string }{
		"aliased resources": {
			manifest: "x-shared: &shared\n  limits: {memory: 1Gi}\n" + header +
				"spec: {template: {spec: {containers: [{name: api, resources: *shared}]}}}\n",
			want: "cannot be patched",
		},
		"second document without a separator line": {
			manifest: header + "...\nkind: Service\n",
			want:     "separated by a --- line",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Render([]byte(tt.manifest), testLiveDeployment(), testRecommendation())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Render error = %v, want it to contain %q\n%s", err, tt.want, got)
			}
		})
	}
}

func TestRenderKustomizePatchSelectsSingleKind(t *testing.T) {
	manifest := []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
spec:
  template:
    spec:
      containers:
        - name: api
          resources:
            requests:
              cpu: 500m
`)

	got, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := strings.Replace(string(manifest), "cpu: 500m\n", "cpu: 120m\n              memory: 256Mi\n", 1)
	if string(got) != want {
		t.Fatalf("Render =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderMatchesKustomizePatchWithoutNamespace(t *testing.T) {
	manifest := []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: other
  namespace: other
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
spec:
  template:
    spec:
      containers:
        - name: api
          resources:
            requests:
              cpu: 500m
`)

	got, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(string(got), "name: api") || !strings.Contains(string(got), "cpu: 120m") {
		t.Fatalf("wrong document selected:\n%s", got)
	}
}

func TestRenderRejectsAmbiguousDocuments(t *testing.T) {
	manifest := []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: other-a
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: other-b
`)

	_, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err == nil {
		t.Fatal("expected ambiguous error")
	}
	if !strings.Contains(err.Error(), "manifest ambiguous") {
		t.Fatalf("error = %v", err)
	}
}

func TestRenderRejectsMissingTarget(t *testing.T) {
	manifest := []byte(`apiVersion: v1
kind: Service
metadata:
  name: api
`)

	_, err := Render(manifest, testLiveDeployment(), testRecommendation())
	if err == nil {
		t.Fatal("expected not found error")
	}
	if !strings.Contains(err.Error(), "manifest not found") {
		t.Fatalf("error = %v", err)
	}
}

type fakeManifestClient struct {
	archive  []byte
	file     forgejo.File
	archived string
	fetched  string
}

func (f *fakeManifestClient) Archive(_ context.Context, ref string) ([]byte, error) {
	f.archived = ref
	return f.archive, nil
}

func (f *fakeManifestClient) GetFile(_ context.Context, path, _ string) (forgejo.File, error) {
	f.fetched = path
	return f.file, nil
}

func TestResolveUsesAnnotation(t *testing.T) {
	live := testLiveDeployment()
	live.Annotations = map[string]string{
		ManifestPathAnnotation: "clusters/prod/apps.yaml",
	}
	client := &fakeManifestClient{file: forgejo.File{SHA: "abc", Content: []byte("content")}}

	got, err := Resolve(context.Background(), client, "clusters/prod", "main", live, testRecommendation())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Path != "clusters/prod/apps.yaml" || got.SHA != "abc" {
		t.Fatalf("manifest = %+v", got)
	}
	if client.archived != "" {
		t.Fatal("annotation should avoid archive search")
	}
}

func TestResolveSearchesArchiveFallback(t *testing.T) {
	filePath := "clusters/prod/apps.yaml"
	content := []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
`)
	archive := tarGzip(t, "repo-main/"+filePath, content)

	client := &fakeManifestClient{
		archive: archive,
		file:    forgejo.File{Path: filePath, SHA: "abc", Content: content},
	}
	got, err := Resolve(context.Background(), client, "clusters/prod", "main", testLiveDeployment(), testRecommendation())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Path != filePath {
		t.Fatalf("path = %q, want %q", got.Path, filePath)
	}
	if client.archived != "main" {
		t.Fatalf("archive ref = %q, want main", client.archived)
	}
}

func tarGzip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}
