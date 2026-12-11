package controller

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
	"github.com/blakeridgway/alidade/internal/publisher"
)

// PolicyLabel links a recommendation to the CostPolicy that produced it.
const PolicyLabel = "alidade.ridgwaysystems.org/policy"

// PublisherReconciler turns recommendations into Forgejo pull requests.
type PublisherReconciler struct {
	client.Client
	Recorder        record.EventRecorder
	SecretNamespace string
	Now             func() time.Time
	ClientFactory   func(url, repository, token string) (publisher.Client, error)
}

// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=rightsizingrecommendations,verbs=get;list;watch
// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=rightsizingrecommendations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=costpolicies,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile publishes a recommendation when its CostPolicy enables it.
func (r *PublisherReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var rec alidadev1alpha1.RightsizingRecommendation
	if err := r.Get(ctx, req.NamespacedName, &rec); err != nil {
		return ctrl.Result{}, fmt.Errorf("get recommendation: %w", client.IgnoreNotFound(err))
	}
	if rec.Status.PRURL != "" {
		return ctrl.Result{}, nil
	}
	if rec.Spec.Target.Kind != "Deployment" {
		return r.finish(ctx, &rec, "UnsupportedKind", "Skipped", "only Deployment recommendations are publishable")
	}

	policy, err := r.policyFor(ctx, &rec)
	if err != nil {
		return ctrl.Result{}, err
	}
	if policy == nil || policy.Spec.GitOps.Provider == "" {
		return ctrl.Result{}, nil
	}
	if !strings.EqualFold(policy.Spec.GitOps.Provider, "forgejo") {
		return r.finish(ctx, &rec, "UnsupportedProvider", "Skipped", "unsupported GitOps provider "+policy.Spec.GitOps.Provider)
	}

	token, err := r.token(ctx, policy)
	if err != nil {
		r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
		return ctrl.Result{}, err
	}

	var live appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{
		Namespace: rec.Spec.Target.Namespace,
		Name:      rec.Spec.Target.Name,
	}, &live); err != nil {
		return ctrl.Result{}, err
	}
	if helmManaged(&live) {
		return r.finish(ctx, &rec, "HelmManaged", "Skipped", "Helm-managed workloads are advisory-only")
	}

	factory := r.ClientFactory
	if factory == nil {
		factory = func(url, repository, token string) (publisher.Client, error) {
			return forgejo.New(url, repository, token)
		}
	}
	forgejoClient, err := factory(policy.Spec.GitOps.URL, policy.Spec.GitOps.Repository, token)
	if err != nil {
		r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
		return ctrl.Result{}, err
	}

	baseBranch := policy.Spec.GitOps.Branch
	if baseBranch == "" {
		baseBranch = "main"
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	opts := publisher.Options{
		Client:         forgejoClient,
		Root:           policy.Spec.GitOps.Path,
		BaseBranch:     baseBranch,
		Live:           &live,
		Recommendation: &rec,
		Now:            now,
	}

	if policy.Spec.DryRun {
		plan, err := publisher.BuildPlan(ctx, opts)
		if err != nil {
			r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
			return ctrl.Result{}, err
		}
		r.event(&rec, corev1.EventTypeNormal, "DryRun",
			fmt.Sprintf("would publish %s on branch %s", plan.Path, plan.Branch))
		return r.finish(ctx, &rec, "DryRun", "DryRun", "dry-run: recommendation rendered but not published")
	}

	result, err := publisher.Publish(ctx, opts)
	if err != nil {
		r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
		if statusErr := r.setPhase(ctx, &rec, "PublishFailed"); statusErr != nil {
			logger.Error(statusErr, "update recommendation status")
		}
		return ctrl.Result{}, err
	}

	rec.Status.PRURL = result.URL
	r.event(&rec, corev1.EventTypeNormal, "Published", "opened "+result.URL)
	return r.finish(ctx, &rec, "PRCreated", "", "pull request created")
}

func (r *PublisherReconciler) policyFor(ctx context.Context, rec *alidadev1alpha1.RightsizingRecommendation) (*alidadev1alpha1.CostPolicy, error) {
	if name := rec.Labels[PolicyLabel]; name != "" {
		var policy alidadev1alpha1.CostPolicy
		err := r.Get(ctx, client.ObjectKey{Name: name}, &policy)
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return &policy, err
	}

	var policy alidadev1alpha1.CostPolicy
	err := r.Get(ctx, client.ObjectKey{Name: "default"}, &policy)
	if err == nil && policy.Spec.GitOps.Provider != "" {
		return &policy, nil
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}

	var list alidadev1alpha1.CostPolicyList
	if err := r.List(ctx, &list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		if list.Items[i].Spec.GitOps.Provider != "" {
			return &list.Items[i], nil
		}
	}
	return nil, nil
}

func (r *PublisherReconciler) token(ctx context.Context, policy *alidadev1alpha1.CostPolicy) (string, error) {
	if policy.Spec.GitOps.TokenSecret == "" {
		return "", fmt.Errorf("gitops.tokenSecret is not set")
	}
	key := policy.Spec.GitOps.TokenSecretKey
	if key == "" {
		key = "token"
	}
	namespace := r.SecretNamespace
	if namespace == "" {
		namespace = os.Getenv("POD_NAMESPACE")
	}
	if namespace == "" {
		namespace = "alidade-system"
	}

	var secret corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: policy.Spec.GitOps.TokenSecret}, &secret); err != nil {
		return "", fmt.Errorf("read token secret %s/%s: %w", namespace, policy.Spec.GitOps.TokenSecret, err)
	}
	token := strings.TrimSpace(string(secret.Data[key]))
	if token == "" {
		return "", fmt.Errorf("token secret %s/%s has no %q value", namespace, policy.Spec.GitOps.TokenSecret, key)
	}
	return token, nil
}

func (r *PublisherReconciler) finish(ctx context.Context, rec *alidadev1alpha1.RightsizingRecommendation, phase, event, message string) (ctrl.Result, error) {
	if event != "" {
		r.event(rec, corev1.EventTypeNormal, event, message)
	}
	if err := r.setPhase(ctx, rec, phase); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *PublisherReconciler) setPhase(ctx context.Context, rec *alidadev1alpha1.RightsizingRecommendation, phase string) error {
	rec.Status.Phase = phase
	if err := r.Status().Update(ctx, rec); err != nil {
		return fmt.Errorf("update recommendation status %s/%s: %w", rec.Namespace, rec.Name, err)
	}
	return nil
}

func (r *PublisherReconciler) event(rec *alidadev1alpha1.RightsizingRecommendation, eventType, reason, message string) {
	if r.Recorder != nil {
		r.Recorder.Event(rec, eventType, reason, message)
	}
}

// SetupWithManager registers the publisher with the manager.
func (r *PublisherReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&alidadev1alpha1.RightsizingRecommendation{}).
		Complete(r)
}

func helmManaged(d *appsv1.Deployment) bool {
	if d.Labels["app.kubernetes.io/managed-by"] == "Helm" {
		return true
	}
	return d.Annotations["meta.helm.sh/release-name"] != "" ||
		d.Annotations["meta.helm.sh/release-namespace"] != ""
}
