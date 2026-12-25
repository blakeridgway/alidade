package controller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
	"github.com/blakeridgway/alidade/internal/publisher"
)

type fakePublisherClient struct {
	file   forgejo.File
	branch string
	put    bool
	pull   forgejo.PullRequest
	open   []forgejo.PullRequest
	closed []int
}

func (f *fakePublisherClient) Archive(context.Context, string) ([]byte, error) {
	return nil, errors.New("archive not expected")
}

func (f *fakePublisherClient) GetFile(context.Context, string, string) (forgejo.File, error) {
	return f.file, nil
}

func (f *fakePublisherClient) EnsureBranch(_ context.Context, name, _ string) error {
	f.branch = name
	return nil
}

func (f *fakePublisherClient) PutFile(context.Context, string, string, string, []byte, string) error {
	f.put = true
	return nil
}

func (f *fakePublisherClient) CreatePullRequest(context.Context, string, string, string, string) (forgejo.PullRequest, error) {
	return f.pull, nil
}

func (f *fakePublisherClient) ListOpenPullRequests(context.Context) ([]forgejo.PullRequest, error) {
	return f.open, nil
}

func (f *fakePublisherClient) ClosePullRequest(_ context.Context, number int) error {
	f.closed = append(f.closed, number)
	return nil
}

func publisherTestObjects(dryRun bool, managedByHelm bool) (*alidadev1alpha1.CostPolicy, *alidadev1alpha1.RightsizingRecommendation, *appsv1.Deployment) {
	policy := &alidadev1alpha1.CostPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: alidadev1alpha1.CostPolicySpec{
			DryRun: dryRun,
			GitOps: alidadev1alpha1.GitOpsTarget{
				Provider:       "forgejo",
				URL:            "https://forgejo.example",
				Repository:     "owner/repo",
				Branch:         "main",
				Path:           "clusters/prod",
				TokenSecret:    "forgejo",
				TokenSecretKey: "token",
			},
		},
	}

	rec := &alidadev1alpha1.RightsizingRecommendation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api",
			Namespace: "prod",
			Labels:    map[string]string{PolicyLabel: "default"},
		},
		Spec: alidadev1alpha1.RightsizingRecommendationSpec{
			Target: alidadev1alpha1.WorkloadRef{Kind: "Deployment", Namespace: "prod", Name: "api"},
			Current: alidadev1alpha1.ResourceAmounts{
				CPUMilli:    500,
				MemoryBytes: 512 * 1024 * 1024,
			},
			Recommended: alidadev1alpha1.ResourceAmounts{
				CPUMilli:    120,
				MemoryBytes: 256 * 1024 * 1024,
			},
		},
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "api",
			Namespace:   "prod",
			Annotations: map[string]string{publisher.ManifestPathAnnotation: "clusters/prod/apps.yaml"},
		},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name: "api",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
						},
					}},
				},
			},
		},
	}
	if managedByHelm {
		deployment.Labels = map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	}
	return policy, rec, deployment
}

func newPublisherTestReconciler(t *testing.T, objects ...ctrlclient.Object) (*PublisherReconciler, *fakePublisherClient, ctrlclient.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := alidadev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	k8s := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(&alidadev1alpha1.RightsizingRecommendation{}).
		Build()

	fakeForgejo := &fakePublisherClient{
		file: forgejo.File{SHA: "abc", Content: []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
spec:
  template:
    spec:
      containers:
        - name: api
          resources:
            requests:
              cpu: 500m
              memory: 512Mi
`)},
		pull: forgejo.PullRequest{Number: 12, URL: "https://forgejo.example/owner/repo/pulls/12"},
	}

	r := &PublisherReconciler{
		Client:          k8s,
		SecretNamespace: "alidade-system",
		ClientFactory: func(string, string, string) (publisher.Client, error) {
			return fakeForgejo, nil
		},
	}
	return r, fakeForgejo, k8s
}

func TestPublisherDryRunDoesNotWrite(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(true, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch != "" || fakeForgejo.put {
		t.Fatal("dry-run performed a repository write")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "DryRun" {
		t.Fatalf("phase = %q, want DryRun", got.Status.Phase)
	}
}

func TestPublisherCreatesPullRequest(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch == "" || !fakeForgejo.put {
		t.Fatal("publisher did not create a branch and commit")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "PRCreated" {
		t.Fatalf("phase = %q, want PRCreated", got.Status.Phase)
	}
	if got.Status.PRURL != "https://forgejo.example/owner/repo/pulls/12" {
		t.Fatalf("PRURL = %q", got.Status.PRURL)
	}
}

func TestPublisherSkipsHelmManaged(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, true)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch != "" {
		t.Fatal("Helm-managed workload should not be published")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "HelmManaged" {
		t.Fatalf("phase = %q, want HelmManaged", got.Status.Phase)
	}
}

func TestPublisherClosesSatisfiedRecommendation(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, false)
	deployment.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU] = resource.MustParse("100m")
	deployment.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = resource.MustParse("128Mi")
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)
	fakeForgejo.open = []forgejo.PullRequest{{
		Number: 5,
		Body:   "<!-- alidade:recommendation=Deployment/prod/api;hash=abc -->",
	}}

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(fakeForgejo.closed) != 1 || fakeForgejo.closed[0] != 5 {
		t.Fatalf("closed = %v, want [5]", fakeForgejo.closed)
	}
	if fakeForgejo.branch != "" || fakeForgejo.put {
		t.Fatal("satisfied recommendation should not publish")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "Satisfied" {
		t.Fatalf("phase = %q, want Satisfied", got.Status.Phase)
	}
}

func TestPublisherClosesPRWhenTargetMissing(t *testing.T) {
	policy, rec, _ := publisherTestObjects(false, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, secret)
	fakeForgejo.open = []forgejo.PullRequest{{
		Number: 7,
		Body:   "<!-- alidade:recommendation=Deployment/prod/api;hash=abc -->",
	}}

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(fakeForgejo.closed) != 1 || fakeForgejo.closed[0] != 7 {
		t.Fatalf("closed = %v, want [7]", fakeForgejo.closed)
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "TargetMissing" {
		t.Fatalf("phase = %q, want TargetMissing", got.Status.Phase)
	}
}

func TestPublisherFinalizerClosesPR(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, false)
	now := metav1.Now()
	rec.DeletionTimestamp = &now
	rec.Finalizers = []string{PublisherFinalizer}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)
	fakeForgejo.open = []forgejo.PullRequest{{
		Number: 6,
		Body:   "<!-- alidade:recommendation=Deployment/prod/api;hash=abc -->",
	}}

	if _, err := r.cleanup(context.Background(), rec); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(fakeForgejo.closed) != 1 || fakeForgejo.closed[0] != 6 {
		t.Fatalf("closed = %v, want [6]", fakeForgejo.closed)
	}

	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err == nil {
		for _, finalizer := range got.Finalizers {
			if finalizer == PublisherFinalizer {
				t.Fatal("publisher finalizer was not removed")
			}
		}
	}
}

func TestPublisherFinalizerHonorsDryRun(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(true, false)
	now := metav1.Now()
	rec.DeletionTimestamp = &now
	rec.Finalizers = []string{PublisherFinalizer}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)
	fakeForgejo.open = []forgejo.PullRequest{{
		Number: 6,
		Body:   "<!-- alidade:recommendation=Deployment/prod/api;hash=abc -->",
	}}

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(fakeForgejo.closed) != 0 {
		t.Fatalf("dry-run closed pull requests %v", fakeForgejo.closed)
	}
	err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &alidadev1alpha1.RightsizingRecommendation{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("recommendation still exists, err = %v", err)
	}
}

func TestPublisherWaitsForSyncAfterMerge(t *testing.T) {
	policy, rec, deployment := publisherTestObjects(false, false)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "forgejo", Namespace: "alidade-system"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	r, fakeForgejo, k8s := newPublisherTestReconciler(t, policy, rec, deployment, secret)
	fakeForgejo.file.Content = []byte(strings.NewReplacer("500m", "120m", "512Mi", "256Mi").Replace(string(fakeForgejo.file.Content)))

	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fakeForgejo.branch != "" || fakeForgejo.put {
		t.Fatal("published a change the base branch already has")
	}
	var got alidadev1alpha1.RightsizingRecommendation
	if err := k8s.Get(context.Background(), ctrlclient.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "AwaitingSync" {
		t.Fatalf("phase = %q, want AwaitingSync", got.Status.Phase)
	}
}

func TestPublisherIgnoresDeletedRecommendation(t *testing.T) {
	_, rec, _ := publisherTestObjects(false, false)
	r, _, _ := newPublisherTestReconciler(t)
	if _, err := r.Reconcile(context.Background(), requestFor(rec)); err != nil {
		t.Fatalf("Reconcile of a deleted recommendation = %v, want nil so it is not retried", err)
	}
}

func TestRecommendationsForPolicy(t *testing.T) {
	policy, own, _ := publisherTestObjects(false, false)
	unlabeled := own.DeepCopy()
	unlabeled.Name, unlabeled.Labels = "unlabeled", nil
	other := own.DeepCopy()
	other.Name, other.Labels = "other", map[string]string{PolicyLabel: "another-policy"}
	r, _, _ := newPublisherTestReconciler(t, policy, own, unlabeled, other)

	var names []string
	for _, req := range r.recommendationsFor(context.Background(), policy) {
		names = append(names, req.Name)
	}
	slices.Sort(names)
	if want := []string{"api", "unlabeled"}; !slices.Equal(names, want) {
		t.Fatalf("recommendationsFor = %v, want %v", names, want)
	}
}

func requestFor(rec *alidadev1alpha1.RightsizingRecommendation) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Namespace: rec.Namespace, Name: rec.Name}}
}
