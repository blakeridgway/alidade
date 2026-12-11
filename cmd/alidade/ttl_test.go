package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/blakeridgway/alidade/internal/ttl"
)

func newTTLTestCommand(t *testing.T, objects ...ctrlclient.Object) (*cobra.Command, *bytes.Buffer, ctrlclient.Client) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

	cmd := newTTLCmdWithClient(func() (ctrlclient.Client, error) { return c, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	return cmd, &out, c
}

func runTTLCommand(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	cmd.SetArgs(args)
	return cmd.Execute()
}

func TestTTLExtend(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "preview",
			Annotations: map[string]string{
				ttl.ExpiresAtAnnotation: "2026-12-10T10:00:00Z",
				ttl.OwnerAnnotation:     "platform",
			},
		},
	}
	cmd, out, c := newTTLTestCommand(t, ns)

	if err := runTTLCommand(t, cmd, "extend", "preview", "24h"); err != nil {
		t.Fatalf("ttl extend: %v", err)
	}

	want := "namespace/preview expires at 2026-12-11T10:00:00Z\n"
	if got := out.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}

	var got corev1.Namespace
	if err := c.Get(context.Background(), ctrlclient.ObjectKey{Name: "preview"}, &got); err != nil {
		t.Fatalf("get namespace: %v", err)
	}
	if annotation := got.Annotations[ttl.ExpiresAtAnnotation]; annotation != "2026-12-11T10:00:00Z" {
		t.Fatalf("annotation = %q, want %q", annotation, "2026-12-11T10:00:00Z")
	}
	if owner := got.Annotations[ttl.OwnerAnnotation]; owner != "platform" {
		t.Fatalf("owner annotation = %q, want platform", owner)
	}
}

func TestTTLSet(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "preview",
			Annotations: map[string]string{
				ttl.ExpiresAtAnnotation: "2026-01-01T00:00:00Z",
			},
		},
	}
	cmd, out, c := newTTLTestCommand(t, ns)

	if err := runTTLCommand(t, cmd, "set", "preview", "2026-12-31T23:59:59+02:00"); err != nil {
		t.Fatalf("ttl set: %v", err)
	}

	want := "namespace/preview expires at 2026-12-31T21:59:59Z\n"
	if got := out.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}

	var got corev1.Namespace
	if err := c.Get(context.Background(), ctrlclient.ObjectKey{Name: "preview"}, &got); err != nil {
		t.Fatalf("get namespace: %v", err)
	}
	if annotation := got.Annotations[ttl.ExpiresAtAnnotation]; annotation != "2026-12-31T21:59:59Z" {
		t.Fatalf("annotation = %q, want %q", annotation, "2026-12-31T21:59:59Z")
	}
}

func TestTTLSetDateOnly(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "preview"}}
	cmd, out, _ := newTTLTestCommand(t, ns)

	if err := runTTLCommand(t, cmd, "set", "preview", "2026-12-31"); err != nil {
		t.Fatalf("ttl set: %v", err)
	}

	want := "namespace/preview expires at 2026-12-31T00:00:00Z\n"
	if got := out.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestTTLExtendRequiresExistingExpiry(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "preview"}}
	cmd, _, _ := newTTLTestCommand(t, ns)

	err := runTTLCommand(t, cmd, "extend", "preview", "24h")
	if err == nil {
		t.Fatal("expected error for namespace without expiry")
	}
	if !strings.Contains(err.Error(), "use `alidade ttl set` first") {
		t.Fatalf("error = %q", err)
	}
}

func TestTTLExtendRejectsBadDuration(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "preview",
			Annotations: map[string]string{
				ttl.ExpiresAtAnnotation: "2026-12-10T10:00:00Z",
			},
		},
	}
	cmd, _, _ := newTTLTestCommand(t, ns)

	if err := runTTLCommand(t, cmd, "extend", "preview", "tomorrow"); err == nil {
		t.Fatal("expected error for invalid duration")
	}
}

func TestTTLSetRejectsBadTimestamp(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "preview"}}
	cmd, _, _ := newTTLTestCommand(t, ns)

	if err := runTTLCommand(t, cmd, "set", "preview", "tomorrow"); err == nil {
		t.Fatal("expected error for invalid timestamp")
	}
}

func TestTTLList(t *testing.T) {
	withExpiry := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "with-expiry",
			Annotations: map[string]string{
				ttl.ExpiresAtAnnotation: "2026-12-11T09:00:00Z",
				ttl.OwnerAnnotation:     "platform",
			},
		},
	}
	withoutExpiry := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "without-expiry"}}
	cmd, out, _ := newTTLTestCommand(t, withExpiry, withoutExpiry)

	if err := runTTLCommand(t, cmd, "list"); err != nil {
		t.Fatalf("ttl list: %v", err)
	}

	got := out.String()
	if !strings.Contains(got, "NAMESPACE") || !strings.Contains(got, "EXPIRES-AT") {
		t.Fatalf("missing header: %q", got)
	}
	if !strings.Contains(got, "with-expiry") || !strings.Contains(got, "2026-12-11T09:00:00Z") {
		t.Fatalf("missing expiry row: %q", got)
	}
	if strings.Contains(got, "without-expiry") {
		t.Fatalf("listed namespace without expiry: %q", got)
	}
}
