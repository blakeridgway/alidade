// Package report computes request weights and savings estimates for reporting.
package report

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
)

// RequestedCPUCores returns the total CPU cores requested by a Deployment's
// pods (per-pod requests multiplied by replicas).
func RequestedCPUCores(d *appsv1.Deployment) float64 {
	replicas := 1.0
	if d.Spec.Replicas != nil {
		replicas = float64(*d.Spec.Replicas)
	}

	var perPod float64
	for _, c := range d.Spec.Template.Spec.Containers {
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			perPod += q.AsApproximateFloat64()
		}
	}
	return perPod * replicas
}

// TotalRequestedCores sums requested CPU cores across Deployments.
func TotalRequestedCores(deps []appsv1.Deployment) float64 {
	var total float64
	for i := range deps {
		total += RequestedCPUCores(&deps[i])
	}
	return total
}

// NamespaceWeights returns CPU request-hours per namespace over the window.
func NamespaceWeights(deps []appsv1.Deployment, window time.Duration) map[string]float64 {
	hours := window.Hours()
	if hours <= 0 {
		hours = 1
	}

	weights := make(map[string]float64)
	for i := range deps {
		d := &deps[i]
		weights[d.Namespace] += RequestedCPUCores(d) * hours
	}
	return weights
}

// MonthlySavings estimates the monthly saving from a recommendation at the
// supplied cost per requested core-month. Recommendations are per pod, so the
// saving is multiplied by replicas. Monetary math stays in decimal.
func MonthlySavings(rec *alidadev1alpha1.RightsizingRecommendation, replicas int32, costPerCoreMonth decimal.Decimal) decimal.Decimal {
	current := decimal.NewFromInt(rec.Spec.Current.CPUMilli).Div(decimal.NewFromInt(1000))
	recommended := decimal.NewFromInt(rec.Spec.Recommended.CPUMilli).Div(decimal.NewFromInt(1000))

	saved := current.Sub(recommended)
	if saved.Sign() <= 0 {
		return decimal.Zero
	}
	return saved.Mul(decimal.NewFromInt32(replicas)).Mul(costPerCoreMonth).Round(2)
}

// FormatMoney renders a decimal with two places and an optional currency.
func FormatMoney(v decimal.Decimal, currency string) string {
	s := v.StringFixed(2)
	if currency == "" {
		return s
	}
	return fmt.Sprintf("%s %s", s, currency)
}
