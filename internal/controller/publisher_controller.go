package controller

import (
	"context"
	"fmt"
	"os"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
	"github.com/blakeridgway/alidade/internal/publisher"
)

const (
	// PolicyLabel links a recommendation to the CostPolicy that produced it.
	PolicyLabel = "alidade.ridgwaysystems.org/policy"
	// PublisherFinalizer lets the operator close open PRs on deletion.
	PublisherFinalizer = "alidade.ridgwaysystems.org/publisher"
)

// PublisherReconciler turns recommendations into Forgejo pull requests.
type PublisherReconciler struct {
	client.Client
	Recorder        record.EventRecorder
	SecretNamespace string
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
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get recommendation: %w", err)
	}
	if !rec.DeletionTimestamp.IsZero() {
		return r.cleanup(ctx, &rec)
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
	forgejoClient, err := r.newForgejoClient(policy, token)
	if err != nil {
		r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
		return ctrl.Result{}, err
	}

	var live appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{
		Namespace: rec.Spec.Target.Namespace,
		Name:      rec.Spec.Target.Name,
	}, &live); err != nil {
		if apierrors.IsNotFound(err) {
			if !policy.Spec.DryRun {
				closed, closeErr := publisher.CloseForRecommendation(ctx, forgejoClient, &rec)
				if closeErr != nil {
					r.event(&rec, corev1.EventTypeWarning, "PublishFailed", closeErr.Error())
					return ctrl.Result{}, closeErr
				}
				r.event(&rec, corev1.EventTypeNormal, "TargetMissing",
					fmt.Sprintf("target deployment no longer exists; closed %d open PR(s)", closed))
			}
			return r.finish(ctx, &rec, "TargetMissing", "", "target deployment no longer exists")
		}
		return ctrl.Result{}, err
	}
	if helmManaged(&live) {
		return r.finish(ctx, &rec, "HelmManaged", "Skipped", "Helm-managed workloads are advisory-only")
	}

	baseBranch := policy.Spec.GitOps.Branch
	if baseBranch == "" {
		baseBranch = "main"
	}
	opts := publisher.Options{
		Client:         forgejoClient,
		Root:           policy.Spec.GitOps.Path,
		BaseBranch:     baseBranch,
		Live:           &live,
		Recommendation: &rec,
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

	if publisher.Satisfied(&live, &rec) {
		closed, err := publisher.CloseForRecommendation(ctx, forgejoClient, &rec)
		if err != nil {
			r.event(&rec, corev1.EventTypeWarning, "PublishFailed", err.Error())
			return ctrl.Result{}, err
		}
		r.event(&rec, corev1.EventTypeNormal, "Satisfied",
			fmt.Sprintf("recommendation already satisfied; closed %d open PR(s)", closed))
		return r.finish(ctx, &rec, "Satisfied", "", "recommendation no longer applies")
	}

	if !controllerutil.ContainsFinalizer(&rec, PublisherFinalizer) {
		controllerutil.AddFinalizer(&rec, PublisherFinalizer)
		if err := r.Update(ctx, &rec); err != nil {
			return ctrl.Result{}, fmt.Errorf("add publisher finalizer: %w", err)
		}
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
	if result.UpToDate {
		return r.finish(ctx, &rec, "AwaitingSync", "AwaitingSync",
			fmt.Sprintf("%s already has the recommended requests; waiting for the workload to sync", result.Path))
	}
	if result.Existing {
		r.event(&rec, corev1.EventTypeNormal, "PRExists", "reused "+result.URL)
	} else {
		r.event(&rec, corev1.EventTypeNormal, "Published", "opened "+result.URL)
	}
	return r.finish(ctx, &rec, "PRCreated", "", "pull request created")
}

func (r *PublisherReconciler) cleanup(ctx context.Context, rec *alidadev1alpha1.RightsizingRecommendation) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if !controllerutil.ContainsFinalizer(rec, PublisherFinalizer) {
		return ctrl.Result{}, nil
	}

	policy, err := r.policyFor(ctx, rec)
	if err != nil {
		return ctrl.Result{}, err
	}
	if policy != nil && !policy.Spec.DryRun && strings.EqualFold(policy.Spec.GitOps.Provider, "forgejo") {
		if token, tokenErr := r.token(ctx, policy); tokenErr != nil {
			r.event(rec, corev1.EventTypeWarning, "PublishFailed", tokenErr.Error())
			logger.Error(tokenErr, "read token while deleting recommendation")
		} else if client, clientErr := r.newForgejoClient(policy, token); clientErr != nil {
			r.event(rec, corev1.EventTypeWarning, "PublishFailed", clientErr.Error())
			logger.Error(clientErr, "create forgejo client while deleting recommendation")
		} else if closed, closeErr := publisher.CloseForRecommendation(ctx, client, rec); closeErr != nil {
			r.event(rec, corev1.EventTypeWarning, "PublishFailed", closeErr.Error())
			logger.Error(closeErr, "close pull requests while deleting recommendation")
		} else {
			logger.Info("closed pull requests for deleted recommendation", "count", closed)
		}
	}

	controllerutil.RemoveFinalizer(rec, PublisherFinalizer)
	if err := r.Update(ctx, rec); err != nil {
		return ctrl.Result{}, fmt.Errorf("remove publisher finalizer: %w", err)
	}
	return ctrl.Result{}, nil
}

func (r *PublisherReconciler) newForgejoClient(policy *alidadev1alpha1.CostPolicy, token string) (publisher.Client, error) {
	if r.ClientFactory != nil {
		return r.ClientFactory(policy.Spec.GitOps.URL, policy.Spec.GitOps.Repository, token)
	}
	return forgejo.New(policy.Spec.GitOps.URL, policy.Spec.GitOps.Repository, token)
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

// SetupWithManager registers the publisher with the manager. Policy spec changes
// requeue their recommendations so that, for example, turning dryRun off takes
// effect without waiting for a recommendation to change.
func (r *PublisherReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&alidadev1alpha1.RightsizingRecommendation{}).
		Watches(&alidadev1alpha1.CostPolicy{},
			handler.EnqueueRequestsFromMapFunc(r.recommendationsFor),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

// recommendationsFor lists the recommendations a policy may publish: its own,
// and unlabeled ones, which policyFor can resolve to any policy.
func (r *PublisherReconciler) recommendationsFor(ctx context.Context, policy client.Object) []reconcile.Request {
	var recs alidadev1alpha1.RightsizingRecommendationList
	if err := r.List(ctx, &recs); err != nil {
		log.FromContext(ctx).Error(err, "list recommendations for policy", "policy", policy.GetName())
		return nil
	}
	var requests []reconcile.Request
	for i := range recs.Items {
		if name := recs.Items[i].Labels[PolicyLabel]; name == "" || name == policy.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&recs.Items[i])})
		}
	}
	return requests
}

func helmManaged(d *appsv1.Deployment) bool {
	if d.Labels["app.kubernetes.io/managed-by"] == "Helm" {
		return true
	}
	return d.Annotations["meta.helm.sh/release-name"] != "" ||
		d.Annotations["meta.helm.sh/release-namespace"] != ""
}
