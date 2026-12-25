package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/blakeridgway/alidade/internal/ttl"
)

func expiredNamespace() *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        "preview",
		Annotations: map[string]string{ttl.ExpiresAtAnnotation: time.Now().Add(-time.Hour).Format(time.RFC3339)},
	}}
}

func reapPreview(t *testing.T, k8s ctrlclient.Client, dryRun bool) (ctrl.Result, *record.FakeRecorder) {
	t.Helper()
	recorder := record.NewFakeRecorder(10)
	r := &TTLReaperReconciler{Client: k8s, Recorder: recorder, DryRun: dryRun, WarningLead: time.Hour}
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: ctrlclient.ObjectKey{Name: "preview"}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	return result, recorder
}

func previewExists(t *testing.T, k8s ctrlclient.Client) bool {
	t.Helper()
	err := k8s.Get(context.Background(), ctrlclient.ObjectKey{Name: "preview"}, &corev1.Namespace{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func ttlScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func TestReaperDeletesExpiredNamespace(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		k8s := fake.NewClientBuilder().WithScheme(ttlScheme(t)).WithObjects(expiredNamespace()).Build()
		_, recorder := reapPreview(t, k8s, dryRun)
		if got := previewExists(t, k8s); got != dryRun {
			t.Errorf("dryRun=%v: namespace exists = %v", dryRun, got)
		}
		if len(recorder.Events) != 1 {
			t.Errorf("dryRun=%v: %d events, want 1", dryRun, len(recorder.Events))
		}
	}
}

func TestReaperHonorsConcurrentExtension(t *testing.T) {
	// The TTL is extended after the reaper reads the namespace.
	extend := func(ctx context.Context, c ctrlclient.WithWatch, key ctrlclient.ObjectKey, obj ctrlclient.Object, opts ...ctrlclient.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		extended := obj.DeepCopyObject().(*corev1.Namespace)
		extended.Annotations[ttl.ExpiresAtAnnotation] = time.Now().Add(24 * time.Hour).Format(time.RFC3339)
		return c.Update(ctx, extended)
	}
	base := fake.NewClientBuilder().WithScheme(ttlScheme(t)).WithObjects(expiredNamespace()).Build()

	result, recorder := reapPreview(t, interceptor.NewClient(base, interceptor.Funcs{Get: extend}), false)
	if !previewExists(t, base) {
		t.Fatal("reaper deleted a namespace whose TTL had just been extended")
	}
	if result.RequeueAfter == 0 {
		t.Fatal("reaper should evaluate the namespace again")
	}
	if len(recorder.Events) != 0 {
		t.Fatalf("unexpected event %q", <-recorder.Events)
	}
}

func TestReaperIgnoresTerminatingNamespace(t *testing.T) {
	ns := expiredNamespace()
	now := metav1.Now()
	ns.DeletionTimestamp = &now
	ns.Finalizers = []string{"example.com/hold"}
	k8s := fake.NewClientBuilder().WithScheme(ttlScheme(t)).WithObjects(ns).Build()

	if _, recorder := reapPreview(t, k8s, false); len(recorder.Events) != 0 {
		t.Fatalf("unexpected event %q", <-recorder.Events)
	}
}
