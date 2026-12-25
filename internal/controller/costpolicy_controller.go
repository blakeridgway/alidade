// Package controller reconciles Alidade custom resources.
package controller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/shopspring/decimal"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/costclient"
	"github.com/blakeridgway/alidade/internal/promql"
	"github.com/blakeridgway/alidade/internal/publisher"
	"github.com/blakeridgway/alidade/internal/report"
)

const (
	// usageHeadroom is the margin kept above P95 usage.
	usageHeadroom = 1.2

	// Changes smaller than 10% or these amounts do not replace an existing
	// recommendation. P95 drifts a little on every reconcile, and each new
	// value would otherwise close the open pull request and open another.
	cpuSlackMilli    = 5
	memorySlackBytes = 1 << 20
)

// CostPolicyReconciler computes rightsizing recommendations from Prometheus.
type CostPolicyReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=costpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=costpolicies/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=alidade.ridgwaysystems.org,resources=rightsizingrecommendations,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=namespaces;pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile implements the cost/capacity control loop.
func (r *CostPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var policy alidadev1alpha1.CostPolicy
	if err := r.Get(ctx, req.NamespacedName, &policy); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if policy.Spec.PrometheusURL == "" {
		policy.Status.ObservedGeneration = policy.Generation
		policy.Status.Phase = "AwaitingPrometheus"
		if err := r.Status().Update(ctx, &policy); err != nil {
			return ctrl.Result{}, err
		}
		logger.Info("prometheusURL is not set; waiting")
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
	}

	lookback := policy.Spec.LookbackWindow.Duration
	if lookback <= 0 {
		lookback = 7 * 24 * time.Hour
	}
	cpuThreshold := policy.Spec.CPUThresholdPercent
	if cpuThreshold <= 0 {
		cpuThreshold = 50
	}
	memThreshold := policy.Spec.MemoryThresholdPercent
	if memThreshold <= 0 {
		memThreshold = 50
	}

	pc := promql.New(policy.Spec.PrometheusURL)

	var deployments appsv1.DeploymentList
	if err := r.List(ctx, &deployments); err != nil {
		return ctrl.Result{}, err
	}

	var costPerCoreMonth decimal.Decimal
	var currency string
	if policy.Spec.IngestEndpoint != "" {
		records, err := costclient.New(policy.Spec.IngestEndpoint).Fetch(ctx)
		if err != nil {
			logger.Error(err, "fetch ingest costs; continuing without cost")
		} else {
			summary := costclient.Summarize(records)
			currency = summary.Currency
			costPerCoreMonth = summary.CostPerCoreMonth(report.TotalRequestedCores(deployments.Items))
			logger.Info("cost baseline",
				"records", summary.Records,
				"monthlyTotal", summary.MonthlyTotal().String(),
				"currency", currency,
				"costPerCoreMonth", costPerCoreMonth.String())
		}
	}

	window := promDuration(lookback)
	// keep holds the workloads whose recommendation must survive this pass.
	keep := make(map[types.NamespacedName]bool)
	for i := range deployments.Items {
		d := &deployments.Items[i]
		if namespaceIgnored(d.Namespace, policy.Spec.IgnoreNamespaces) {
			continue
		}
		if d.Spec.Replicas == nil || *d.Spec.Replicas == 0 {
			continue
		}
		key := client.ObjectKeyFromObject(d)

		var current alidadev1alpha1.ResourceAmounts
		current.CPUMilli, current.MemoryBytes = publisher.DeploymentRequests(d)

		proposed, complete, err := proposeRequests(ctx, pc, d, window, current, cpuThreshold, memThreshold)
		if err != nil {
			logger.Error(err, "leaving recommendation unchanged", "deployment", d.Name, "namespace", d.Namespace)
			keep[key] = true
			continue
		}
		if !complete {
			logger.Info("usage data is missing; keeping the current request", "deployment", d.Name, "namespace", d.Namespace)
		}
		if proposed == current {
			// Without data there is no evidence either way, so an existing
			// recommendation is neither refreshed nor withdrawn.
			keep[key] = !complete
			continue
		}
		keep[key] = true

		rec := &alidadev1alpha1.RightsizingRecommendation{
			ObjectMeta: metav1.ObjectMeta{
				Name:      d.Name,
				Namespace: d.Namespace,
			},
		}

		op, err := controllerutil.CreateOrUpdate(ctx, r.Client, rec, func() error {
			if rec.Labels == nil {
				rec.Labels = map[string]string{}
			}
			rec.Labels["alidade.ridgwaysystems.org/workload"] = d.Name
			rec.Labels[PolicyLabel] = policy.Name

			recommended := proposed
			if rec.Spec.Current == current && settled(rec.Spec.Recommended, proposed) {
				recommended = rec.Spec.Recommended
			}
			rec.Spec = alidadev1alpha1.RightsizingRecommendationSpec{
				Target: alidadev1alpha1.WorkloadRef{
					Kind: "Deployment", Namespace: d.Namespace, Name: d.Name,
				},
				Current:     current,
				Recommended: recommended,
				Confidence:  "medium",
				Window:      window,
			}

			if costPerCoreMonth.Sign() > 0 {
				saved := report.MonthlySavings(rec, *d.Spec.Replicas, costPerCoreMonth)
				rec.Spec.EstimatedMonthlySavings = report.FormatMoney(saved, currency)
			} else {
				rec.Spec.EstimatedMonthlySavings = ""
			}
			return nil
		})
		if err != nil {
			logger.Error(err, "reconcile recommendation", "deployment", d.Name, "namespace", d.Namespace)
			continue
		}
		logger.Info("reconciled recommendation", "deployment", d.Name, "namespace", d.Namespace, "operation", op)
	}

	if err := r.withdrawStale(ctx, policy.Name, keep); err != nil {
		return ctrl.Result{}, err
	}

	policy.Status.ObservedGeneration = policy.Generation
	policy.Status.Phase = "Reconciled"
	if err := r.Status().Update(ctx, &policy); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: 30 * time.Minute}, nil
}

// withdrawStale deletes the policy's recommendations that no longer apply: the
// workload is gone, ignored, scaled to zero, or now uses what it requests. The
// publisher's finalizer closes any open pull request.
func (r *CostPolicyReconciler) withdrawStale(ctx context.Context, policyName string, keep map[types.NamespacedName]bool) error {
	var recs alidadev1alpha1.RightsizingRecommendationList
	if err := r.List(ctx, &recs, client.MatchingLabels{PolicyLabel: policyName}); err != nil {
		return fmt.Errorf("list recommendations: %w", err)
	}
	for i := range recs.Items {
		rec := &recs.Items[i]
		if keep[client.ObjectKeyFromObject(rec)] || !rec.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, rec); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("withdraw recommendation %s/%s: %w", rec.Namespace, rec.Name, err)
		}
		log.FromContext(ctx).Info("withdrew recommendation that no longer applies", "recommendation", rec.Name, "namespace", rec.Namespace)
	}
	return nil
}

// SetupWithManager registers the reconciler.
func (r *CostPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&alidadev1alpha1.CostPolicy{}).
		Complete(r)
}

func cpuQuery(d *appsv1.Deployment, window string) string {
	return fmt.Sprintf(
		`quantile_over_time(0.95, sum(rate(container_cpu_usage_seconds_total{namespace=%q,container!="",pod=~%q}[5m]))[%s:5m])`,
		d.Namespace, podPattern(d.Name), window,
	)
}

func memoryQuery(d *appsv1.Deployment, window string) string {
	return fmt.Sprintf(
		`quantile_over_time(0.95, sum(container_memory_working_set_bytes{namespace=%q,container!="",pod=~%q})[%s:5m])`,
		d.Namespace, podPattern(d.Name), window,
	)
}

// podPattern matches the pods of one Deployment, which are named
// <deployment>-<template hash>-<suffix>. Matching the Kubernetes suffix
// alphabet keeps "api" from also counting the pods of "api-gateway".
func podPattern(deployment string) string {
	const (
		suffixChar = "[bcdfghjklmnpqrstvwxz2456789]"
		// Longer names make Kubernetes truncate the generated pod name.
		maxExactName = 46
	)
	name := regexp.QuoteMeta(deployment)
	if len(deployment) > maxExactName {
		return name + "-.*"
	}
	return name + "-" + suffixChar + "{1,10}-" + suffixChar + "{5}"
}

// proposeRequests returns the per-pod requests to recommend for d. Missing data
// must never look like over-provisioning: a resource without usage data keeps
// its current request, and complete is false.
func proposeRequests(ctx context.Context, pc *promql.Client, d *appsv1.Deployment, window string, current alidadev1alpha1.ResourceAmounts, cpuThreshold, memThreshold int32) (proposed alidadev1alpha1.ResourceAmounts, complete bool, err error) {
	proposed, complete = current, true
	replicas := float64(*d.Spec.Replicas)

	if current.CPUMilli > 0 {
		cores, err := pc.Query(ctx, cpuQuery(d, window))
		switch {
		case errors.Is(err, promql.ErrNoData):
			complete = false
		case err != nil:
			return current, false, fmt.Errorf("query CPU usage: %w", err)
		default:
			proposed.CPUMilli = proposeRequest(current.CPUMilli, publisher.MinCPURequest(d), cores*1000/replicas, cpuThreshold)
		}
	}
	if current.MemoryBytes > 0 {
		bytes, err := pc.Query(ctx, memoryQuery(d, window))
		switch {
		case errors.Is(err, promql.ErrNoData):
			complete = false
		case err != nil:
			return current, false, fmt.Errorf("query memory usage: %w", err)
		default:
			proposed.MemoryBytes = proposeRequest(current.MemoryBytes, 0, bytes/replicas, memThreshold)
		}
	}
	return proposed, complete, nil
}

// proposeRequest returns the per-pod request to recommend for one resource. A
// resource at or above the threshold is not over-requested and keeps its
// request; a recommendation never raises one, which could exceed its limit, and
// never goes below minimum.
func proposeRequest(request, minimum int64, usedPerPod float64, thresholdPercent int32) int64 {
	if usedPerPod*100 >= float64(request)*float64(thresholdPercent) {
		return request
	}
	return min(request, max(minimum, int64(usedPerPod*usageHeadroom)))
}

// settled reports whether next is close enough to prev to keep prev.
func settled(prev, next alidadev1alpha1.ResourceAmounts) bool {
	return withinSlack(prev.CPUMilli, next.CPUMilli, cpuSlackMilli) &&
		withinSlack(prev.MemoryBytes, next.MemoryBytes, memorySlackBytes)
}

func withinSlack(prev, next, slack int64) bool {
	return max(prev-next, next-prev) <= max(prev/10, slack)
}

func promDuration(d time.Duration) string {
	return fmt.Sprintf("%ds", int64(d.Seconds()))
}
