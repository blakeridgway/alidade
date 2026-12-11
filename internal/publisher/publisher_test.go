package publisher

import (
	"context"
	"strings"
	"testing"
	"time"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

type fakePublishClient struct {
	fakeManifestClient
	branchName string
	branchFrom string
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
}

func (f *fakePublishClient) EnsureBranch(_ context.Context, name, from string) error {
	f.branchName = name
	f.branchFrom = from
	return nil
}

func (f *fakePublishClient) PutFile(_ context.Context, filePath, branch, message string, content []byte, sha string) error {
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
	now := time.Date(2026, 12, 11, 5, 30, 0, 0, time.UTC)

	got, err := Publish(context.Background(), Options{
		Client:         client,
		Root:           "clusters/prod",
		BaseBranch:     "main",
		Live:           live,
		Recommendation: rec,
		Now:            now,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	wantBranch := "alidade/rightsize-prod-api-20261211-053000"
	if got.Branch != wantBranch {
		t.Fatalf("branch = %q, want %q", got.Branch, wantBranch)
	}
	if client.branchName != wantBranch || client.branchFrom != "main" {
		t.Fatalf("EnsureBranch = %q from %q", client.branchName, client.branchFrom)
	}
	if client.putPath != "clusters/prod/apps.yaml" || client.putSHA != "abc" {
		t.Fatalf("PutFile path/sha = %q/%q", client.putPath, client.putSHA)
	}
	if !strings.Contains(string(client.putContent), "cpu: 120m") ||
		!strings.Contains(string(client.putContent), "memory: 256Mi") {
		t.Fatalf("patched content:\n%s", client.putContent)
	}
	if client.prHead != wantBranch || client.prBase != "main" {
		t.Fatalf("PR head/base = %q/%q", client.prHead, client.prBase)
	}
	if !strings.Contains(client.prTitle, "CPU 500m -> 120m") {
		t.Fatalf("PR title = %q", client.prTitle)
	}
	if !strings.Contains(client.prBody, "Manifest: `clusters/prod/apps.yaml`") {
		t.Fatalf("PR body = %q", client.prBody)
	}
	if got.Number != 9 || got.URL == "" {
		t.Fatalf("result = %+v", got)
	}
}

func TestBranchNameSanitizes(t *testing.T) {
	rec := &alidadev1alpha1.RightsizingRecommendation{}
	rec.Spec.Target.Namespace = "Prod_Apps"
	rec.Spec.Target.Name = "API/v2"

	got := BranchName(rec, time.Date(2026, 12, 11, 5, 30, 0, 0, time.UTC))
	want := "alidade/rightsize-prod-apps-api-v2-20261211-053000"
	if got != want {
		t.Fatalf("BranchName = %q, want %q", got, want)
	}
}
