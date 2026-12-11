package publisher

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/blakeridgway/alidade/internal/forgejo"
)

type fakeForgejoServer struct {
	mu       sync.Mutex
	content  []byte
	open     []forgejo.PullRequest
	branches map[string]bool
	nextPR   int

	branchPosts int
	puts        int
	prPosts     int
	closes      int
}

func newFakeForgejoServer(content []byte) *fakeForgejoServer {
	return &fakeForgejoServer{content: content, branches: map[string]bool{}}
}

func (f *fakeForgejoServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const prefix = "/api/v1/repos/owner/repo"
	path := strings.TrimPrefix(r.URL.Path, prefix)
	filePath := "clusters/prod/apps.yaml"

	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/contents/"):
		sha := "base"
		if ref := r.URL.Query().Get("ref"); ref != "main" {
			sha = "branch"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path":    filePath,
			"sha":     sha,
			"type":    "file",
			"content": base64.StdEncoding.EncodeToString(f.content),
		})

	case r.Method == http.MethodGet && path == "/pulls":
		f.mu.Lock()
		defer f.mu.Unlock()
		out := make([]map[string]any, 0, len(f.open))
		for _, pr := range f.open {
			out = append(out, map[string]any{
				"number":   pr.Number,
				"html_url": pr.URL,
				"title":    pr.Title,
				"body":     pr.Body,
				"state":    "open",
				"head":     map[string]string{"ref": pr.Head},
			})
		}
		_ = json.NewEncoder(w).Encode(out)

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/branches/"):
		branch := strings.TrimPrefix(path, "/branches/")
		f.mu.Lock()
		exists := f.branches[branch]
		f.mu.Unlock()
		if !exists {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodPost && path == "/branches":
		var body struct {
			NewBranch string `json:"new_branch"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.branches[body.NewBranch] = true
		f.branchPosts++
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)

	case r.Method == http.MethodPut && strings.HasPrefix(path, "/contents/"):
		f.mu.Lock()
		f.puts++
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodPost && path == "/pulls":
		var body struct {
			Head  string `json:"head"`
			Base  string `json:"base"`
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.nextPR++
		pr := forgejo.PullRequest{
			Number: f.nextPR,
			URL:    fmt.Sprintf("https://forgejo.example/owner/repo/pulls/%d", f.nextPR),
			Head:   body.Head,
			Title:  body.Title,
			Body:   body.Body,
			State:  "open",
		}
		f.open = append(f.open, pr)
		f.prPosts++
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number":   pr.Number,
			"html_url": pr.URL,
			"title":    pr.Title,
			"body":     pr.Body,
			"state":    "open",
			"head":     map[string]string{"ref": pr.Head},
		})

	case r.Method == http.MethodPatch && strings.HasPrefix(path, "/pulls/"):
		number, err := strconv.Atoi(strings.TrimPrefix(path, "/pulls/"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		kept := f.open[:0]
		for _, pr := range f.open {
			if pr.Number != number {
				kept = append(kept, pr)
			}
		}
		f.open = kept
		f.closes++
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)

	default:
		http.NotFound(w, r)
	}
}

const testManifest = `apiVersion: apps/v1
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
`

func testPublisherOptions(t *testing.T, server *httptest.Server) Options {
	t.Helper()
	client, err := forgejo.New(server.URL, "owner/repo", "token")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	live := testLiveDeployment()
	live.Annotations = map[string]string{ManifestPathAnnotation: "clusters/prod/apps.yaml"}
	return Options{
		Client:         client,
		Root:           "clusters/prod",
		BaseBranch:     "main",
		Live:           live,
		Recommendation: testRecommendation(),
	}
}

func TestPublishIsIdempotentOverHTTP(t *testing.T) {
	fake := newFakeForgejoServer([]byte(testManifest))
	server := httptest.NewServer(fake)
	defer server.Close()
	opts := testPublisherOptions(t, server)

	first, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("first Publish: %v", err)
	}
	if first.Existing {
		t.Fatal("first publish should create a PR")
	}
	second, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("second Publish: %v", err)
	}
	if !second.Existing || second.Number != first.Number {
		t.Fatalf("second result = %+v, first = %+v", second, first)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.branchPosts != 1 || fake.puts != 1 || fake.prPosts != 1 || fake.closes != 0 {
		t.Fatalf("writes: branches=%d puts=%d prs=%d closes=%d",
			fake.branchPosts, fake.puts, fake.prPosts, fake.closes)
	}
}

func TestPublishClosesStaleOverHTTP(t *testing.T) {
	fake := newFakeForgejoServer([]byte(testManifest))
	rec := testRecommendation()
	fake.open = []forgejo.PullRequest{{
		Number: 1,
		URL:    "https://forgejo.example/owner/repo/pulls/1",
		Head:   "alidade/rightsize-prod-api-oldhash",
		Body:   "<!-- " + recommendationMarker(rec) + ";hash=oldhash -->",
		State:  "open",
	}}
	server := httptest.NewServer(fake)
	defer server.Close()
	opts := testPublisherOptions(t, server)

	got, err := Publish(context.Background(), opts)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if got.Existing {
		t.Fatal("stale PR should be replaced")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.closes != 1 || fake.prPosts != 1 || len(fake.open) != 1 {
		t.Fatalf("closes=%d prs=%d open=%d", fake.closes, fake.prPosts, len(fake.open))
	}
	if fake.open[0].Body == "" || !strings.Contains(fake.open[0].Body, ";hash=") {
		t.Fatalf("new PR body = %q", fake.open[0].Body)
	}
}
