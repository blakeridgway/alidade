package publisher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

const (
	// markerPrefix starts the PR body comment that identifies a workload.
	markerPrefix   = "alidade:recommendation="
	contentHashLen = 12

	// minCPUMilli is the smallest CPU request proposed for a container, so that
	// an idle workload is still guaranteed some CPU when it wakes up.
	minCPUMilli = 10
)

// Client is the Forgejo surface needed to publish and clean up recommendations.
type Client interface {
	ManifestClient
	EnsureBranch(ctx context.Context, name, from string) error
	PutFile(ctx context.Context, filePath, branch, message string, content []byte, sha string) error
	CreatePullRequest(ctx context.Context, head, base, title, body string) (forgejo.PullRequest, error)
	ListOpenPullRequests(ctx context.Context) ([]forgejo.PullRequest, error)
	ClosePullRequest(ctx context.Context, number int) error
}

// Options describes one publish attempt.
type Options struct {
	Client         Client
	Root           string
	BaseBranch     string
	Live           *appsv1.Deployment
	Recommendation *alidadev1alpha1.RightsizingRecommendation
}

// Plan is the rendered change before any repository writes.
type Plan struct {
	Branch   string
	Hash     string
	Path     string
	Content  []byte
	Manifest Manifest
}

// Result describes a published or already-open pull request. UpToDate means the
// base branch already has the recommended values, so no pull request is needed.
type Result struct {
	Branch   string
	Hash     string
	Path     string
	Number   int
	URL      string
	Existing bool
	UpToDate bool
}

// BuildPlan resolves the owning manifest and renders the patched deployment.
func BuildPlan(ctx context.Context, opts Options) (Plan, error) {
	if opts.Client == nil {
		return Plan{}, fmt.Errorf("forgejo client is required")
	}
	if opts.Live == nil {
		return Plan{}, fmt.Errorf("live deployment is required")
	}
	if opts.Recommendation == nil {
		return Plan{}, fmt.Errorf("recommendation is required")
	}
	if strings.TrimSpace(opts.BaseBranch) == "" {
		return Plan{}, fmt.Errorf("base branch is required")
	}

	manifest, err := Resolve(ctx, opts.Client, opts.Root, opts.BaseBranch, opts.Live, opts.Recommendation)
	if err != nil {
		return Plan{}, err
	}
	content, err := Render(manifest.Content, opts.Live, opts.Recommendation)
	if err != nil {
		return Plan{}, err
	}
	hash := ContentHash([]byte(manifest.Path + "\x00" + opts.BaseBranch + "\x00" + string(content)))
	return Plan{
		Branch:   BranchName(opts.Recommendation, hash),
		Hash:     hash,
		Path:     manifest.Path,
		Content:  content,
		Manifest: manifest,
	}, nil
}

// Publish creates a branch, commits the rendered manifest, and opens a PR.
// Equivalent open PRs are reused and stale PRs for the same workload are
// closed. Nothing is opened when the base branch already has the change.
func Publish(ctx context.Context, opts Options) (Result, error) {
	plan, err := BuildPlan(ctx, opts)
	if err != nil {
		return Result{}, err
	}
	if bytes.Equal(plan.Content, plan.Manifest.Content) {
		if _, err := CloseForRecommendation(ctx, opts.Client, opts.Recommendation); err != nil {
			return Result{}, err
		}
		return Result{Path: plan.Path, UpToDate: true}, nil
	}

	open, err := opts.Client.ListOpenPullRequests(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("list open pull requests: %w", err)
	}
	existing, stale := classifyPullRequests(open, opts.Recommendation, plan)
	for _, pr := range stale {
		if err := opts.Client.ClosePullRequest(ctx, pr.Number); err != nil {
			return Result{}, fmt.Errorf("close stale pull request #%d: %w", pr.Number, err)
		}
	}
	if existing != nil {
		return Result{
			Branch:   existing.Head,
			Hash:     plan.Hash,
			Path:     plan.Path,
			Number:   existing.Number,
			URL:      existing.URL,
			Existing: true,
		}, nil
	}

	if err := opts.Client.EnsureBranch(ctx, plan.Branch, opts.BaseBranch); err != nil {
		return Result{}, fmt.Errorf("create branch %s: %w", plan.Branch, err)
	}
	sha := ""
	file, err := opts.Client.GetFile(ctx, plan.Path, plan.Branch)
	if err == nil {
		sha = file.SHA
	} else if !forgejo.IsNotFound(err) {
		return Result{}, fmt.Errorf("read manifest %s on branch %s: %w", plan.Path, plan.Branch, err)
	}
	if err := opts.Client.PutFile(ctx, plan.Path, plan.Branch, CommitMessage(opts.Recommendation), plan.Content, sha); err != nil {
		return Result{}, fmt.Errorf("commit manifest %s: %w", plan.Path, err)
	}
	pr, err := opts.Client.CreatePullRequest(ctx, plan.Branch, opts.BaseBranch,
		Title(opts.Recommendation), Body(opts.Recommendation, plan.Path, plan.Hash))
	if err != nil {
		return Result{}, fmt.Errorf("create pull request: %w", err)
	}
	return Result{
		Branch: plan.Branch,
		Hash:   plan.Hash,
		Path:   plan.Path,
		Number: pr.Number,
		URL:    pr.URL,
	}, nil
}

// CloseForRecommendation closes every open pull request that belongs to rec.
func CloseForRecommendation(ctx context.Context, client Client, rec *alidadev1alpha1.RightsizingRecommendation) (int, error) {
	open, err := client.ListOpenPullRequests(ctx)
	if err != nil {
		return 0, fmt.Errorf("list open pull requests: %w", err)
	}
	closed := 0
	for _, pr := range open {
		if !sameRecommendation(pr, rec) {
			continue
		}
		if err := client.ClosePullRequest(ctx, pr.Number); err != nil {
			return closed, fmt.Errorf("close pull request #%d: %w", pr.Number, err)
		}
		closed++
	}
	return closed, nil
}

// Satisfied reports whether the live deployment already meets the
// recommendation, so an open PR is no longer needed.
func Satisfied(live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) bool {
	if live == nil || rec == nil {
		return false
	}
	cpu, mem := DeploymentRequests(live)
	return !needsCut(cpu, rec.Spec.Current.CPUMilli, rec.Spec.Recommended.CPUMilli) &&
		!needsCut(mem, rec.Spec.Current.MemoryBytes, rec.Spec.Recommended.MemoryBytes)
}

// needsCut reports whether a live request still exceeds a proposed reduction. A
// resource whose current and recommended values match has no proposed change.
func needsCut(live, current, recommended int64) bool {
	return recommended != current && live > recommended
}

// DeploymentRequests totals the container requests in a deployment.
func DeploymentRequests(live *appsv1.Deployment) (cpuMilli, memBytes int64) {
	if live == nil {
		return 0, 0
	}
	for _, c := range live.Spec.Template.Spec.Containers {
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			cpuMilli += q.MilliValue()
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			memBytes += q.Value()
		}
	}
	return cpuMilli, memBytes
}

// MinCPURequest returns the lowest CPU total to recommend for a deployment:
// minCPUMilli for each container that requests CPU, or the container's current
// request where that is already lower.
func MinCPURequest(live *appsv1.Deployment) int64 {
	var total int64
	for _, c := range live.Spec.Template.Spec.Containers {
		cpu, _ := containerRequests(c)
		total += min(cpu, minCPUMilli)
	}
	return total
}

// ContentHash returns a short stable hash for a rendered manifest.
func ContentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])[:contentHashLen]
}

// BranchName returns a stable branch name for a recommendation and content.
func BranchName(rec *alidadev1alpha1.RightsizingRecommendation, hash string) string {
	return fmt.Sprintf("alidade/rightsize-%s-%s-%s",
		sanitizeRef(rec.Spec.Target.Namespace),
		sanitizeRef(rec.Spec.Target.Name),
		hash,
	)
}

// CommitMessage is used for the manifest commit.
func CommitMessage(rec *alidadev1alpha1.RightsizingRecommendation) string {
	return fmt.Sprintf("rightsize: %s/%s resource requests", rec.Spec.Target.Namespace, rec.Spec.Target.Name)
}

// Title is the pull-request title. It names only the resources that change.
func Title(rec *alidadev1alpha1.RightsizingRecommendation) string {
	current, recommended := rec.Spec.Current, rec.Spec.Recommended
	var changes []string
	if current.CPUMilli != recommended.CPUMilli {
		changes = append(changes, fmt.Sprintf("CPU %s -> %s", formatCPU(current.CPUMilli), formatCPU(recommended.CPUMilli)))
	}
	if current.MemoryBytes != recommended.MemoryBytes {
		changes = append(changes, fmt.Sprintf("memory %s -> %s", formatMemory(current.MemoryBytes), formatMemory(recommended.MemoryBytes)))
	}
	return fmt.Sprintf("rightsize: %s/%s %s", rec.Spec.Target.Namespace, rec.Spec.Target.Name, strings.Join(changes, ", "))
}

// Body describes the recommendation and the file that was patched.
func Body(rec *alidadev1alpha1.RightsizingRecommendation, manifestPath, hash string) string {
	var b strings.Builder
	b.WriteString("Automated rightsizing proposal from Alidade.\n\n")
	fmt.Fprintf(&b, "| Resource | Current | Recommended |\n")
	fmt.Fprintf(&b, "|---|---|---|\n")
	fmt.Fprintf(&b, "| CPU | %s | %s |\n", formatCPU(rec.Spec.Current.CPUMilli), formatCPU(rec.Spec.Recommended.CPUMilli))
	fmt.Fprintf(&b, "| Memory | %s | %s |\n\n", formatMemory(rec.Spec.Current.MemoryBytes), formatMemory(rec.Spec.Recommended.MemoryBytes))
	fmt.Fprintf(&b, "Workload: `%s/%s/%s`\n", rec.Spec.Target.Kind, rec.Spec.Target.Namespace, rec.Spec.Target.Name)
	fmt.Fprintf(&b, "Manifest: `%s`\n", manifestPath)
	fmt.Fprintf(&b, "Recommendation: `%s/%s`\n", rec.Namespace, rec.Name)
	if rec.Spec.EstimatedMonthlySavings != "" {
		fmt.Fprintf(&b, "Estimated monthly savings: %s\n", rec.Spec.EstimatedMonthlySavings)
	}
	b.WriteString("\nAlidade never mutates live workloads; review the diff before merging.")
	fmt.Fprintf(&b, "\n\n<!-- %s;hash=%s -->\n", recommendationMarker(rec), hash)
	return b.String()
}

func classifyPullRequests(open []forgejo.PullRequest, rec *alidadev1alpha1.RightsizingRecommendation, plan Plan) (*forgejo.PullRequest, []forgejo.PullRequest) {
	var existing *forgejo.PullRequest
	var stale []forgejo.PullRequest
	for i := range open {
		pr := &open[i]
		if !sameRecommendation(*pr, rec) {
			continue
		}
		if pr.Head == plan.Branch || hashFromBody(pr.Body) == plan.Hash {
			if existing == nil {
				existing = pr
				continue
			}
		}
		stale = append(stale, *pr)
	}
	return existing, stale
}

func sameRecommendation(pr forgejo.PullRequest, rec *alidadev1alpha1.RightsizingRecommendation) bool {
	if strings.Contains(pr.Body, markerPrefix) {
		return strings.Contains(pr.Body, recommendationMarker(rec)+";")
	}
	// Someone edited the marker out. A bare prefix match is not enough: the
	// prefix for "api" also starts the branches of "api-gateway".
	hash, ok := strings.CutPrefix(pr.Head, branchPrefix(rec))
	return ok && isContentHash(hash)
}

func isContentHash(s string) bool {
	return len(s) == contentHashLen && strings.Trim(s, "0123456789abcdef") == ""
}

func recommendationMarker(rec *alidadev1alpha1.RightsizingRecommendation) string {
	return fmt.Sprintf("%s%s/%s/%s", markerPrefix,
		rec.Spec.Target.Kind, rec.Spec.Target.Namespace, rec.Spec.Target.Name)
}

func branchPrefix(rec *alidadev1alpha1.RightsizingRecommendation) string {
	return fmt.Sprintf("alidade/rightsize-%s-%s-",
		sanitizeRef(rec.Spec.Target.Namespace),
		sanitizeRef(rec.Spec.Target.Name),
	)
}

func hashFromBody(body string) string {
	i := strings.Index(body, markerPrefix)
	if i < 0 {
		return ""
	}
	rest := body[i+len(markerPrefix):]
	j := strings.Index(rest, ";hash=")
	if j < 0 {
		return ""
	}
	rest = rest[j+len(";hash="):]
	if k := strings.IndexAny(rest, " \n\r\t-"); k >= 0 {
		rest = rest[:k]
	}
	return rest
}

func formatCPU(milli int64) string {
	return resource.NewMilliQuantity(milli, resource.DecimalSI).String()
}

func formatMemory(bytes int64) string {
	return resource.NewQuantity(bytes, resource.BinarySI).String()
}

func sanitizeRef(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	cleaned := strings.Trim(b.String(), "-.")
	if cleaned == "" {
		return "workload"
	}
	return cleaned
}
