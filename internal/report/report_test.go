package report

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
)

func deployment(namespace, name string, replicas int32, cpu string) appsv1.Deployment {
	return appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU: resource.MustParse(cpu),
							},
						},
					}},
				},
			},
		},
	}
}

func TestRequestedCPUCores(t *testing.T) {
	d := deployment("payments", "api", 3, "500m")
	if got := RequestedCPUCores(&d); got != 1.5 {
		t.Fatalf("RequestedCPUCores = %v, want 1.5", got)
	}
}

func TestNamespaceWeights(t *testing.T) {
	deps := []appsv1.Deployment{
		deployment("payments", "api", 2, "500m"),
		deployment("payments", "worker", 1, "1"),
		deployment("search", "index", 4, "250m"),
	}

	weights := NamespaceWeights(deps, 2*time.Hour)
	if got := weights["payments"]; got != 4 {
		t.Fatalf("payments weight = %v, want 4", got)
	}
	if got := weights["search"]; got != 2 {
		t.Fatalf("search weight = %v, want 2", got)
	}
	if got := TotalRequestedCores(deps); got != 3 {
		t.Fatalf("TotalRequestedCores = %v, want 3", got)
	}
}

func TestMonthlySavings(t *testing.T) {
	rec := &alidadev1alpha1.RightsizingRecommendation{
		Spec: alidadev1alpha1.RightsizingRecommendationSpec{
			Current:     alidadev1alpha1.ResourceAmounts{CPUMilli: 2000},
			Recommended: alidadev1alpha1.ResourceAmounts{CPUMilli: 500},
		},
	}

	got := MonthlySavings(rec, 1, decimal.RequireFromString("10"))
	if want := decimal.RequireFromString("15"); !got.Equal(want) {
		t.Fatalf("MonthlySavings = %s, want %s", got, want)
	}
	if got, want := MonthlySavings(rec, 4, decimal.RequireFromString("10")), decimal.RequireFromString("60"); !got.Equal(want) {
		t.Fatalf("MonthlySavings with 4 replicas = %s, want %s", got, want)
	}
	if got := MonthlySavings(rec, 1, decimal.Zero); !got.IsZero() {
		t.Fatalf("MonthlySavings with zero rate = %s, want 0", got)
	}
}
