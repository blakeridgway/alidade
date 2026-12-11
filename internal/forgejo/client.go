// Package forgejo is a small client for the Forgejo/Gitea API.
package forgejo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxArchiveBytes = 50 << 20

// File is a decoded repository file.
type File struct {
	Path    string
	SHA     string
	Content []byte
}

// PullRequest identifies a pull request.
type PullRequest struct {
	Number int
	URL    string
	Head   string
	Title  string
	Body   string
	State  string
}

// APIError is a non-2xx response from Forgejo.
type APIError struct {
	StatusCode int
	Status     string
	Body       string
}

func (e *APIError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("forgejo returned %s", e.Status)
	}
	return fmt.Sprintf("forgejo returned %s: %s", e.Status, e.Body)
}

// IsNotFound reports whether err is a Forgejo 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Client talks to one Forgejo repository.
type Client struct {
	apiURL string
	owner  string
	repo   string
	token  string
	hc     *http.Client
}

// New returns a client for a repository in owner/name form.
func New(baseURL, repository, token string) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, fmt.Errorf("parse forgejo URL: %w", err)
	}
	if parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("forgejo URL must be absolute http(s), got %q", baseURL)
	}

	owner, name, ok := strings.Cut(strings.TrimSpace(repository), "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("forgejo repository must be owner/name, got %q", repository)
	}

	return &Client{
		apiURL: strings.TrimRight(parsed.String(), "/") + "/api/v1",
		owner:  owner,
		repo:   name,
		token:  token,
		hc:     &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// EnsureBranch returns nil when the branch exists; otherwise it creates it
// from the given base branch.
func (c *Client) EnsureBranch(ctx context.Context, name, from string) error {
	err := c.do(ctx, http.MethodGet, c.repoPath()+"/branches/"+url.PathEscape(name), nil, nil)
	if err == nil {
		return nil
	}
	if !IsNotFound(err) {
		return err
	}
	return c.do(ctx, http.MethodPost, c.repoPath()+"/branches", map[string]string{
		"new_branch": name,
		"old_branch": from,
	}, nil)
}

// GetFile reads and decodes a file at ref.
func (c *Client) GetFile(ctx context.Context, filePath, ref string) (File, error) {
	var raw struct {
		Content string `json:"content"`
		SHA     string `json:"sha"`
		Path    string `json:"path"`
		Type    string `json:"type"`
	}
	query := url.Values{"ref": {ref}}
	if err := c.do(ctx, http.MethodGet, c.contentsPath(filePath)+"?"+query.Encode(), nil, &raw); err != nil {
		return File{}, err
	}
	if raw.Type != "" && raw.Type != "file" {
		return File{}, fmt.Errorf("%s is a %s, not a file", filePath, raw.Type)
	}

	content, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(raw.Content))
	if err != nil {
		return File{}, fmt.Errorf("decode %s: %w", filePath, err)
	}
	if raw.Path == "" {
		raw.Path = filePath
	}
	return File{Path: raw.Path, SHA: raw.SHA, Content: content}, nil
}

// PutFile creates or updates a file on branch. sha must be the current file
// SHA when updating.
func (c *Client) PutFile(ctx context.Context, filePath, branch, message string, content []byte, sha string) error {
	method := http.MethodPut
	body := map[string]string{
		"branch":  branch,
		"content": base64.StdEncoding.EncodeToString(content),
		"message": message,
	}
	if sha == "" {
		method = http.MethodPost
	} else {
		body["sha"] = sha
	}
	return c.do(ctx, method, c.contentsPath(filePath), body, nil)
}

// CreatePullRequest opens a pull request and returns its metadata.
func (c *Client) CreatePullRequest(ctx context.Context, head, base, title, body string) (PullRequest, error) {
	var raw pullResponse
	err := c.do(ctx, http.MethodPost, c.repoPath()+"/pulls", map[string]string{
		"head":  head,
		"base":  base,
		"title": title,
		"body":  body,
	}, &raw)
	if err != nil {
		return PullRequest{}, err
	}
	return raw.pullRequest(), nil
}

// ListOpenPullRequests returns up to 500 open pull requests.
func (c *Client) ListOpenPullRequests(ctx context.Context) ([]PullRequest, error) {
	const limit = 50
	var all []PullRequest
	for page := 1; page <= 10; page++ {
		query := url.Values{
			"state": {"open"},
			"limit": {strconv.Itoa(limit)},
			"page":  {strconv.Itoa(page)},
		}
		var raw []pullResponse
		if err := c.do(ctx, http.MethodGet, c.repoPath()+"/pulls?"+query.Encode(), nil, &raw); err != nil {
			return nil, err
		}
		for _, pr := range raw {
			all = append(all, pr.pullRequest())
		}
		if len(raw) < limit {
			break
		}
	}
	return all, nil
}

// ClosePullRequest closes an open pull request.
func (c *Client) ClosePullRequest(ctx context.Context, number int) error {
	return c.do(ctx, http.MethodPatch, c.repoPath()+"/pulls/"+strconv.Itoa(number),
		map[string]string{"state": "closed"}, nil)
}

type pullResponse struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Title string `json:"title"`
	Body  string `json:"body"`
	State string `json:"state"`
}

func (p pullResponse) pullRequest() PullRequest {
	return PullRequest{
		Number: p.Number,
		URL:    p.HTMLURL,
		Head:   p.Head.Ref,
		Title:  p.Title,
		Body:   p.Body,
		State:  p.State,
	}
}

// Archive downloads a repository archive for ref. It is used for the manifest
// search fallback.
func (c *Client) Archive(ctx context.Context, ref string) ([]byte, error) {
	endpoint := c.apiURL + c.repoPath() + "/archive/" + url.PathEscape(ref) + ".tar.gz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "token "+c.token)

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &APIError{StatusCode: resp.StatusCode, Status: resp.Status, Body: strings.TrimSpace(string(body))}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArchiveBytes {
		return nil, fmt.Errorf("repository archive exceeds %d bytes", maxArchiveBytes)
	}
	return data, nil
}

func (c *Client) repoPath() string {
	return "/repos/" + url.PathEscape(c.owner) + "/" + url.PathEscape(c.repo)
}

func (c *Client) contentsPath(filePath string) string {
	filePath = strings.Trim(filePath, "/")
	if filePath == "" {
		return c.repoPath() + "/contents"
	}
	parts := strings.Split(filePath, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return c.repoPath() + "/contents/" + strings.Join(parts, "/")
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.apiURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "token "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &APIError{StatusCode: resp.StatusCode, Status: resp.Status, Body: strings.TrimSpace(string(data))}
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode forgejo response: %w", err)
		}
	}
	return nil
}
