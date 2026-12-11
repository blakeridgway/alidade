// Package controller reconciles Alidade custom resources.
package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/costclient"
	"github.com/blakeridgway/alidade/internal/promql"
	"github.com/blakeridgway/alidade/internal/report"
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
	for i := range deployments.Items {
		d := &deployments.Items[i]
		if namespaceIgnored(d.Namespace, policy.Spec.IgnoreNamespaces) {
			continue
		}
		if d.Spec.Replicas == nil || *d.Spec.Replicas == 0 {
			continue
		}
		replicas := float64(*d.Spec.Replicas)

		cpuReq, memReq := podRequests(d)
		if cpuReq <= 0 && memReq <= 0 {
			continue
		}

		cpuUsed, cpuErr := pc.Query(ctx, cpuQuery(d, window))
		memUsed, memErr := pc.Query(ctx, memoryQuery(d, window))

		// Missing data must never look like over-provisioning.
		if cpuErr != nil {
			cpuUsed = cpuReq * replicas
		}
		if memErr != nil {
			memUsed = memReq * replicas
		}

		cpuRatio := ratio(cpuUsed, cpuReq*replicas)
		memRatio := ratio(memUsed, memReq*replicas)
		if cpuRatio*100 >= float64(cpuThreshold) && memRatio*100 >= float64(memThreshold) {
			continue
		}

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

			rec.Spec = alidadev1alpha1.RightsizingRecommendationSpec{
				Target: alidadev1alpha1.WorkloadRef{
					Kind: "Deployment", Namespace: d.Namespace, Name: d.Name,
				},
				Current: alidadev1alpha1.ResourceAmounts{
					CPUMilli:    int64(cpuReq * 1000),
					MemoryBytes: int64(memReq),
				},
				Recommended: alidadev1alpha1.ResourceAmounts{
					CPUMilli:    int64(usedPerPod(cpuUsed, replicas) * 1.2 * 1000),
					MemoryBytes: int64(usedPerPod(memUsed, replicas) * 1.2),
				},
				Confidence: "medium",
				Window:     window,
			}

			if costPerCoreMonth.Sign() > 0 {
				saved := report.MonthlySavings(rec, costPerCoreMonth)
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

	policy.Status.ObservedGeneration = policy.Generation
	policy.Status.Phase = "Reconciled"
	if err := r.Status().Update(ctx, &policy); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: 30 * time.Minute}, nil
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
		d.Namespace, d.Name+"-.*", window,
	)
}

func memoryQuery(d *appsv1.Deployment, window string) string {
	return fmt.Sprintf(
		`quantile_over_time(0.95, sum(container_memory_working_set_bytes{namespace=%q,container!="",pod=~%q})[%s:5m])`,
		d.Namespace, d.Name+"-.*", window,
	)
}

func podRequests(d *appsv1.Deployment) (cpuCores, memBytes float64) {
	for _, c := range d.Spec.Template.Spec.Containers {
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			cpuCores += q.AsApproximateFloat64()
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			memBytes += q.AsApproximateFloat64()
		}
	}
	return cpuCores, memBytes
}

func ratio(used, requested float64) float64 {
	if requested <= 0 {
		return 1
	}
	return used / requested
}

func usedPerPod(total, replicas float64) float64 {
	if replicas <= 0 {
		return total
	}
	return total / replicas
}

func promDuration(d time.Duration) string {
	return fmt.Sprintf("%ds", int64(d.Seconds()))
}
