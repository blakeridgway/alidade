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
	if !strings.Contains(string(got), "cpu: 120m") {
		t.Fatalf("patch not rendered:\n%s", got)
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
