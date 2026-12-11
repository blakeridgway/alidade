package forgejo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := New(server.URL, "owner/repo", "secret-token")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestEnsureBranchCreatesMissingBranch(t *testing.T) {
	var created bool
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "token secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/owner/repo/branches/alidade/rightsize":
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/owner/repo/branches":
			var body struct {
				NewBranch string `json:"new_branch"`
				OldBranch string `json:"old_branch"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode branch body: %v", err)
				return
			}
			if body.NewBranch != "alidade/rightsize" || body.OldBranch != "main" {
				t.Errorf("branch body = %+v", body)
			}
			created = true
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})

	if err := c.EnsureBranch(context.Background(), "alidade/rightsize", "main"); err != nil {
		t.Fatalf("EnsureBranch: %v", err)
	}
	if !created {
		t.Fatal("branch was not created")
	}
}

func TestEnsureBranchExistingDoesNotCreate(t *testing.T) {
	var created bool
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			created = true
		}
		w.WriteHeader(http.StatusOK)
	})

	if err := c.EnsureBranch(context.Background(), "main", "main"); err != nil {
		t.Fatalf("EnsureBranch: %v", err)
	}
	if created {
		t.Fatal("existing branch should not be created")
	}
}

func TestGetFile(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/v1/repos/owner/repo/contents/clusters/prod/apps/api.yaml" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("ref"); got != "main" {
			t.Errorf("ref = %q, want main", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path":    "clusters/prod/apps/api.yaml",
			"sha":     "abc123",
			"type":    "file",
			"content": base64.StdEncoding.EncodeToString([]byte("kind: Deployment\n")),
		})
	})

	file, err := c.GetFile(context.Background(), "clusters/prod/apps/api.yaml", "main")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	if file.SHA != "abc123" {
		t.Fatalf("SHA = %q", file.SHA)
	}
	if string(file.Content) != "kind: Deployment\n" {
		t.Fatalf("Content = %q", file.Content)
	}
}

func TestPutFileUpdate(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		if r.URL.Path != "/api/v1/repos/owner/repo/contents/clusters/prod/apps/api.yaml" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body struct {
			Branch  string `json:"branch"`
			Content string `json:"content"`
			Message string `json:"message"`
			SHA     string `json:"sha"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if body.Branch != "alidade/rightsize" || body.SHA != "abc123" {
			t.Errorf("body = %+v", body)
		}
		if body.Message != "rightsize: prod/api" {
			t.Errorf("message = %q", body.Message)
		}
		decoded, err := base64.StdEncoding.DecodeString(body.Content)
		if err != nil {
			t.Errorf("decode content: %v", err)
			return
		}
		if string(decoded) != "patched" {
			t.Errorf("content = %q", decoded)
		}
		w.WriteHeader(http.StatusOK)
	})

	err := c.PutFile(context.Background(), "clusters/prod/apps/api.yaml", "alidade/rightsize", "rightsize: prod/api", []byte("patched"), "abc123")
	if err != nil {
		t.Fatalf("PutFile: %v", err)
	}
}

func TestListOpenPullRequests(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/v1/repos/owner/repo/pulls" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("state"); got != "open" {
			t.Errorf("state = %q, want open", got)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"number":   3,
			"html_url": "https://forgejo.example/owner/repo/pulls/3",
			"title":    "rightsize: prod/api",
			"body":     "body",
			"state":    "open",
			"head":     map[string]string{"ref": "alidade/rightsize-prod-api-abc123"},
		}})
	})

	prs, err := c.ListOpenPullRequests(context.Background())
	if err != nil {
		t.Fatalf("ListOpenPullRequests: %v", err)
	}
	if len(prs) != 1 {
		t.Fatalf("len = %d, want 1", len(prs))
	}
	if prs[0].Number != 3 || prs[0].Head != "alidade/rightsize-prod-api-abc123" || prs[0].State != "open" {
		t.Fatalf("pull request = %+v", prs[0])
	}
}

func TestClosePullRequest(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s, want PATCH", r.Method)
		}
		if r.URL.Path != "/api/v1/repos/owner/repo/pulls/12" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body struct {
			State string `json:"state"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if body.State != "closed" {
			t.Errorf("state = %q, want closed", body.State)
		}
		w.WriteHeader(http.StatusOK)
	})

	if err := c.ClosePullRequest(context.Background(), 12); err != nil {
		t.Fatalf("ClosePullRequest: %v", err)
	}
}

func TestCreatePullRequest(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/api/v1/repos/owner/repo/pulls" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body struct {
			Head  string `json:"head"`
			Base  string `json:"base"`
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if body.Head != "alidade/rightsize" || body.Base != "main" {
			t.Errorf("body = %+v", body)
		}
		if body.Title != "rightsize: prod/api" {
			t.Errorf("title = %q", body.Title)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number":   7,
			"html_url": "https://forgejo.example/owner/repo/pulls/7",
		})
	})

	pr, err := c.CreatePullRequest(context.Background(), "alidade/rightsize", "main", "rightsize: prod/api", "body")
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if pr.Number != 7 || !strings.Contains(pr.URL, "/pulls/7") {
		t.Fatalf("pull request = %+v", pr)
	}
}
