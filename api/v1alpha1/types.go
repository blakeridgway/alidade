// Package v1alpha1 contains the Alidade API types.
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is the group and version for this API.
	GroupVersion = schema.GroupVersion{Group: "alidade.ridgwaysystems.org", Version: "v1alpha1"}

	// SchemeBuilder registers the API types with a scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds the types to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// CostPolicy configures cluster-wide cost and rightsizing behavior.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=cp
type CostPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   CostPolicySpec   `json:"spec,omitempty"`
	Status CostPolicyStatus `json:"status,omitempty"`
}

// CostPolicySpec is the desired behavior for the cost control loop.
type CostPolicySpec struct {
	// PrometheusURL is the base URL of the Prometheus HTTP API.
	PrometheusURL string `json:"prometheusURL,omitempty"`
	// IngestEndpoint is the gRPC/HTTP endpoint of alidade-ingest.
	IngestEndpoint string `json:"ingestEndpoint,omitempty"`
	// LookbackWindow is the historical window used for percentiles.
	LookbackWindow metav1.Duration `json:"lookbackWindow,omitempty"`
	// CPUThresholdPercent is the utilization below which CPU is considered over-requested.
	CPUThresholdPercent int32 `json:"cpuThresholdPercent,omitempty"`
	// MemoryThresholdPercent is the utilization below which memory is considered over-requested.
	MemoryThresholdPercent int32 `json:"memoryThresholdPercent,omitempty"`
	// AllocationStrategy is either "requests" or "usage".
	AllocationStrategy string `json:"allocationStrategy,omitempty"`
	// IgnoreNamespaces adds to the built-in ignore list (kube-system,
	// kube-public, kube-node-lease, alidade-system).
	IgnoreNamespaces []string `json:"ignoreNamespaces,omitempty"`
	// DryRun suppresses all outbound writes when true.
	// +kubebuilder:default=true
	DryRun bool `json:"dryRun,omitempty"`
	// TTLDefault is applied to annotated namespaces without an explicit expiry.
	TTLDefault *metav1.Duration `json:"ttlDefault,omitempty"`
	// GitOps points at the repository that owns the manifests.
	GitOps GitOpsTarget `json:"gitops,omitempty"`
}

// GitOpsTarget describes where pull requests are opened.
type GitOpsTarget struct {
	// Provider is the SCM provider. Currently only "forgejo" is supported.
	Provider string `json:"provider,omitempty"`
	// URL is the base URL of the Forgejo instance.
	URL string `json:"url,omitempty"`
	// Repository is the owner/name of the GitOps repository.
	Repository string `json:"repository,omitempty"`
	// Branch is the base branch for pull requests.
	Branch string `json:"branch,omitempty"`
	// Path is the directory containing manifests.
	Path string `json:"path,omitempty"`
	// TokenSecret is the name of the Secret holding an API token.
	TokenSecret string `json:"tokenSecret,omitempty"`
	// TokenSecretKey is the key inside TokenSecret.
	TokenSecretKey string `json:"tokenSecretKey,omitempty"`
}

// CostPolicyStatus is the observed state of a CostPolicy.
type CostPolicyStatus struct {
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	Phase              string `json:"phase,omitempty"`
}

// CostPolicyList is a list of CostPolicy objects.
// +kubebuilder:object:root=true
type CostPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CostPolicy `json:"items"`
}

// RightsizingRecommendation is a proposed change to a workload's resource requests.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
type RightsizingRecommendation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RightsizingRecommendationSpec   `json:"spec,omitempty"`
	Status RightsizingRecommendationStatus `json:"status,omitempty"`
}

// RightsizingRecommendationSpec describes the current and proposed requests.
type RightsizingRecommendationSpec struct {
	Target                  WorkloadRef     `json:"target"`
	Current                 ResourceAmounts `json:"current"`
	Recommended             ResourceAmounts `json:"recommended"`
	Confidence              string          `json:"confidence,omitempty"`
	Window                  string          `json:"window,omitempty"`
	EstimatedMonthlySavings string          `json:"estimatedMonthlySavings,omitempty"`
}

// WorkloadRef identifies the workload a recommendation applies to.
type WorkloadRef struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// ResourceAmounts is a language-neutral resource request.
type ResourceAmounts struct {
	CPUMilli    int64 `json:"cpuMilli"`
	MemoryBytes int64 `json:"memoryBytes"`
}

// RightsizingRecommendationStatus is the observed state of a recommendation.
type RightsizingRecommendationStatus struct {
	Phase string `json:"phase,omitempty"`
	PRURL string `json:"prURL,omitempty"`
}

// RightsizingRecommendationList is a list of recommendations.
// +kubebuilder:object:root=true
type RightsizingRecommendationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RightsizingRecommendation `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&CostPolicy{}, &CostPolicyList{},
		&RightsizingRecommendation{}, &RightsizingRecommendationList{},
	)
}
