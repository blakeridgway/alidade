package publisher

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

type fakePublishClient struct {
	fakeManifestClient
	branchName string
	branchFrom string
	put        bool
	putPath    string
	putBranch  string
	putMessage string
	putContent []byte
	putSHA     string
	prHead     string
	prBase     string
	prTitle    string
	prBody     string
	pr         forgejo.PullRequest
	open       []forgejo.PullRequest
	closed     []int
}

func (f *fakePublishClient) EnsureBranch(_ context.Context, name, from string) error {
	f.branchName = name
	f.branchFrom = from
	return nil
}

func (f *fakePublishClient) PutFile(_ context.Context, filePath, branch, message string, content []byte, sha string) error {
	f.put = true
	f.putPath = filePath
	f.putBranch = branch
	f.putMessage = message
	f.putContent = content
	f.putSHA = sha
	return nil
}

func (f *fakePublishClient) CreatePullRequest(_ context.Context, head, base, title, body string) (forgejo.PullRequest, error) {
	f.prHead = head
	f.prBase = base
	f.prTitle = title
	f.prBody = body
	return f.pr, nil
}

func (f *fakePublishClient) ListOpenPullRequests(context.Context) ([]forgejo.PullRequest, error) {
	return f.open, nil
}

func (f *fakePublishClient) ClosePullRequest(_ context.Context, number int) error {
	f.closed = append(f.closed, number)
	return nil
}

func TestPublish(t *testing.T) {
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
              cpu: 500m
              memory: 512Mi
`)
	live := testLiveDeployment()
	live.Annotations = map[string]string{ManifestPathAnnotation: "clusters/prod/apps.yaml"}
	rec := testRecommendation()

	client := &fakePublishClient{
		fakeManifestClient: fakeManifestClient{
			file: forgejo.File{SHA: "abc", Content: manifest},
		},
		pr: forgejo.PullRequest{Number: 9, URL: "https://forgejo.example/owner/repo/pulls/9"},
	}
	got, err := Publish(context.Background(), Options{
		Client:         client,
		Root:           "clusters/prod",
		BaseBranch:     "main",
		Live:           live,
		Recommendation: rec,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	if !strings.HasPrefix(got.Branch, "alidade/rightsize-prod-api-") || len(got.Hash) != 12 {
		t.Fatalf("branch/hash = %q/%q", got.Branch, got.Hash)
	}
	if client.branchName != got.Branch || client.branchFrom != "main" {
		t.Fatalf("EnsureBranch = %q from %q", client.branchName, client.branchFrom)
	}
	if client.putPath != "clusters/prod/apps.yaml" || client.putSHA != "abc" {
		t.Fatalf("PutFile path/sha = %q/%q", client.putPath, client.putSHA)
	}
	if !strings.Contains(string(client.putContent), "cpu: 120m") ||
		!strings.Contains(string(client.putContent), "memory: 256Mi") {
		t.Fatalf("patched content:\n%s", client.putContent)
	}
	if client.prHead != got.Branch || client.prBase != "main" {
		t.Fatalf("PR head/base = %q/%q", client.prHead, client.prBase)
	}
	if !strings.Contains(client.prTitle, "CPU 500m -> 120m") {
		t.Fatalf("PR title = %q", client.prTitle)
	}
	if !strings.Contains(client.prBody, "Manifest: `clusters/prod/apps.yaml`") {
		t.Fatalf("PR body = %q", client.prBody)
	}
	if !strings.Contains(client.prBody, ";hash="+got.Hash) {
		t.Fatalf("PR body missing content hash: %q", client.prBody)
	}
	if got.Number != 9 || got.URL == "" || got.Existing {
		t.Fatalf("result = %+v", got)
	}
}

func newPublishFixture() (*fakePublishClient, Options) {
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
              cpu: 500m
              memory: 512Mi
`)
	live := testLiveDeployment()
	live.Annotations = map[string]string{ManifestPathAnnotation: "clusters/prod/apps.yaml"}
	rec := testRecommendation()
	client := &fakePublishClient{
		fakeManifestClient: fakeManifestClient{
			file: forgejo.File{SHA: "abc", Content: manifest},
		},
		pr: forgejo.PullRequest{Number: 9, URL: "https://forgejo.example/owner/repo/pulls/9"},
	}
	return client, Options{
		Client:         client,
		Root:           "clusters/prod",
		BaseBranch:     "main",
		Live:           live,
		Recommendation: rec,
	}
}

func TestPublishSkipsEquivalentOpenPR(t *testing.T) {
	client, opts := newPublishFixture()
	plan, err := BuildPlan(context.Background(), opts)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	client.open = []forgejo.PullRequest{{
		Number: 3,
		URL:    "https://forgejo.example/owner/repo/pulls/3",
		Head:   "alidade/rightsize-prod-api-differentbranch",
		Body:   "<!-- " + recommendationMarker(opts.Recommendation) + ";hash=" + plan.Hash + " -->",
		State:  "open",
	}}

	got, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if !got.Existing || got.Number != 3 {
		t.Fatalf("result = %+v", got)
	}
	if client.branchName != "" || client.put || client.prHead != "" {
		t.Fatal("equivalent PR should not write to the repository")
	}
}

func TestPublishClosesStaleOpenPR(t *testing.T) {
	client, opts := newPublishFixture()
	oldHash := "000000000000"
	client.open = []forgejo.PullRequest{{
		Number: 4,
		URL:    "https://forgejo.example/owner/repo/pulls/4",
		Head:   "alidade/rightsize-prod-api-" + oldHash,
		Body:   "<!-- " + recommendationMarker(opts.Recommendation) + ";hash=" + oldHash + " -->",
		State:  "open",
	}}

	got, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(client.closed) != 1 || client.closed[0] != 4 {
		t.Fatalf("closed = %v, want [4]", client.closed)
	}
	if got.Existing || client.branchName == "" || !client.put || client.prHead == "" {
		t.Fatalf("new PR not created: result=%+v client=%+v", got, client)
	}
}

func TestPublishSkipsWhenBaseBranchHasTheChange(t *testing.T) {
	client, opts := newPublishFixture()
	plan, err := BuildPlan(context.Background(), opts)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	// The pull request was merged, but the live workload has not synced yet.
	client.file.Content = plan.Content
	client.open = []forgejo.PullRequest{{
		Number: 5,
		Body:   "<!-- " + recommendationMarker(opts.Recommendation) + ";hash=000000000000 -->",
	}}

	got, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if !got.UpToDate || client.branchName != "" || client.put || client.prHead != "" {
		t.Fatalf("published an empty change: result=%+v client=%+v", got, client)
	}
	if len(client.closed) != 1 || client.closed[0] != 5 {
		t.Fatalf("closed = %v, want [5]", client.closed)
	}
}

func TestSameRecommendation(t *testing.T) {
	rec := testRecommendation() // Deployment/prod/api
	const gatewayBranch = "alidade/rightsize-prod-api-gateway-abc123def456"
	tests := []struct {
		name string
		pr   forgejo.PullRequest
		want bool
	}{
		{name: "own marker", pr: forgejo.PullRequest{Head: "renamed", Body: "alidade:recommendation=Deployment/prod/api;hash=x"}, want: true},
		{name: "own branch, marker removed", pr: forgejo.PullRequest{Head: "alidade/rightsize-prod-api-abc123def456"}, want: true},
		{name: "longer name", pr: forgejo.PullRequest{Head: gatewayBranch, Body: "alidade:recommendation=Deployment/prod/api-gateway;hash=x"}},
		{name: "longer name, marker removed", pr: forgejo.PullRequest{Head: gatewayBranch}},
		{name: "own branch, marker of another workload", pr: forgejo.PullRequest{Head: "alidade/rightsize-prod-api-abc123def456", Body: "alidade:recommendation=Deployment/other/web;hash=x"}},
		{name: "unrelated", pr: forgejo.PullRequest{Head: "feature/api"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sameRecommendation(tt.pr, rec); got != tt.want {
				t.Fatalf("sameRecommendation(%+v) = %v, want %v", tt.pr, got, tt.want)
			}
		})
	}
}

func TestCloseForRecommendation(t *testing.T) {
	rec := testRecommendation()
	client := &fakePublishClient{open: []forgejo.PullRequest{
		{Number: 1, Body: "<!-- " + recommendationMarker(rec) + ";hash=abc -->"},
		{Number: 2, Body: "<!-- alidade:recommendation=Deployment/other/ns;hash=abc -->"},
	}}

	closed, err := CloseForRecommendation(context.Background(), client, rec)
	if err != nil {
		t.Fatalf("CloseForRecommendation: %v", err)
	}
	if closed != 1 || len(client.closed) != 1 || client.closed[0] != 1 {
		t.Fatalf("closed = %v, want [1]", client.closed)
	}
}

func TestSatisfied(t *testing.T) {
	rec := testRecommendation()
	live := testLiveDeployment()
	if Satisfied(live, rec) {
		t.Fatal("500m/512Mi should not satisfy a 120m/256Mi recommendation")
	}

	live.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU] = resource.MustParse("100m")
	live.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = resource.MustParse("128Mi")
	if !Satisfied(live, rec) {
		t.Fatal("100m/128Mi should satisfy a 120m/256Mi recommendation")
	}

	// Memory has no proposed change, so its live value is irrelevant.
	rec.Spec.Recommended.MemoryBytes = rec.Spec.Current.MemoryBytes
	live.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
	if !Satisfied(live, rec) {
		t.Fatal("a resource without a proposed change should not block satisfaction")
	}
}

func TestTitleNamesOnlyChangedResources(t *testing.T) {
	rec := testRecommendation()
	if got, want := Title(rec), "rightsize: prod/api CPU 500m -> 120m, memory 512Mi -> 256Mi"; got != want {
		t.Errorf("Title = %q, want %q", got, want)
	}
	rec.Spec.Recommended.CPUMilli = rec.Spec.Current.CPUMilli
	if got, want := Title(rec), "rightsize: prod/api memory 512Mi -> 256Mi"; got != want {
		t.Errorf("Title = %q, want %q", got, want)
	}
}

func TestBranchNameSanitizes(t *testing.T) {
	rec := &alidadev1alpha1.RightsizingRecommendation{}
	rec.Spec.Target.Namespace = "Prod_Apps"
	rec.Spec.Target.Name = "API/v2"

	got := BranchName(rec, "abc123def456")
	want := "alidade/rightsize-prod-apps-api-v2-abc123def456"
	if got != want {
		t.Fatalf("BranchName = %q, want %q", got, want)
	}
}
