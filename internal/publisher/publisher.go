package publisher

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

// Client is the Forgejo surface needed to publish a recommendation.
type Client interface {
	ManifestClient
	EnsureBranch(ctx context.Context, name, from string) error
	PutFile(ctx context.Context, filePath, branch, message string, content []byte, sha string) error
	CreatePullRequest(ctx context.Context, head, base, title, body string) (forgejo.PullRequest, error)
}

// Options describes one publish attempt.
type Options struct {
	Client         Client
	Root           string
	BaseBranch     string
	Live           *appsv1.Deployment
	Recommendation *alidadev1alpha1.RightsizingRecommendation
	Now            time.Time
}

// Plan is the rendered change before any repository writes.
type Plan struct {
	Branch   string
	Path     string
	Content  []byte
	Manifest Manifest
}

// Result describes a published pull request.
type Result struct {
	Branch string
	Path   string
	Number int
	URL    string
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
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}

	manifest, err := Resolve(ctx, opts.Client, opts.Root, opts.BaseBranch, opts.Live, opts.Recommendation)
	if err != nil {
		return Plan{}, err
	}
	content, err := Render(manifest.Content, opts.Live, opts.Recommendation)
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		Branch:   BranchName(opts.Recommendation, opts.Now),
		Path:     manifest.Path,
		Content:  content,
		Manifest: manifest,
	}, nil
}

// Publish creates a branch, commits the rendered manifest, and opens a PR.
func Publish(ctx context.Context, opts Options) (Result, error) {
	plan, err := BuildPlan(ctx, opts)
	if err != nil {
		return Result{}, err
	}
	if err := opts.Client.EnsureBranch(ctx, plan.Branch, opts.BaseBranch); err != nil {
		return Result{}, fmt.Errorf("create branch %s: %w", plan.Branch, err)
	}
	if err := opts.Client.PutFile(ctx, plan.Path, plan.Branch, CommitMessage(opts.Recommendation), plan.Content, plan.Manifest.SHA); err != nil {
		return Result{}, fmt.Errorf("commit manifest %s: %w", plan.Path, err)
	}
	pr, err := opts.Client.CreatePullRequest(ctx, plan.Branch, opts.BaseBranch,
		Title(opts.Recommendation), Body(opts.Recommendation, plan.Path))
	if err != nil {
		return Result{}, fmt.Errorf("create pull request: %w", err)
	}
	return Result{Branch: plan.Branch, Path: plan.Path, Number: pr.Number, URL: pr.URL}, nil
}

// BranchName returns a unique, readable branch name for a recommendation.
func BranchName(rec *alidadev1alpha1.RightsizingRecommendation, now time.Time) string {
	return fmt.Sprintf("alidade/rightsize-%s-%s-%s",
		sanitizeRef(rec.Spec.Target.Namespace),
		sanitizeRef(rec.Spec.Target.Name),
		now.UTC().Format("20060102-150405"),
	)
}

// CommitMessage is used for the manifest commit.
func CommitMessage(rec *alidadev1alpha1.RightsizingRecommendation) string {
	return fmt.Sprintf("rightsize: %s/%s resource requests", rec.Spec.Target.Namespace, rec.Spec.Target.Name)
}

// Title is the pull-request title.
func Title(rec *alidadev1alpha1.RightsizingRecommendation) string {
	return fmt.Sprintf("rightsize: %s/%s CPU %s -> %s",
		rec.Spec.Target.Namespace,
		rec.Spec.Target.Name,
		formatCPU(rec.Spec.Current.CPUMilli),
		formatCPU(rec.Spec.Recommended.CPUMilli),
	)
}

// Body describes the recommendation and the file that was patched.
func Body(rec *alidadev1alpha1.RightsizingRecommendation, manifestPath string) string {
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
	return b.String()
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
