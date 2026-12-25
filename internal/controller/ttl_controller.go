package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/blakeridgway/alidade/internal/ttl"
)

// TTLReaperReconciler deletes namespaces whose expiry annotation has passed.
type TTLReaperReconciler struct {
	client.Client
	Recorder    record.EventRecorder
	DryRun      bool
	WarningLead time.Duration
}

// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile implements the opt-in namespace expiry loop.
func (r *TTLReaperReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var ns corev1.Namespace
	if err := r.Get(ctx, req.NamespacedName, &ns); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ns.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	result, err := ttl.Evaluate(&ns, time.Now(), r.WarningLead)
	if err != nil {
		if r.Recorder != nil {
			r.Recorder.Eventf(&ns, corev1.EventTypeWarning, "InvalidTTL", "invalid %s annotation: %v", ttl.ExpiresAtAnnotation, err)
		}
		logger.Error(err, "invalid namespace TTL", "namespace", ns.Name)
		return ctrl.Result{}, nil
	}

	switch result.Decision {
	case ttl.Reap:
		if r.DryRun {
			if r.Recorder != nil {
				r.Recorder.Eventf(&ns, corev1.EventTypeNormal, "Reaped", "dry-run: would delete namespace expired at %s", result.Expiry.Format(time.RFC3339))
			}
			logger.Info("dry-run: would reap namespace", "namespace", ns.Name, "expiredAt", result.Expiry)
			return ctrl.Result{}, nil
		}

		// The decision came from a cached read. Delete only that exact version,
		// so a TTL extended in the meantime is honored.
		err := r.Delete(ctx, &ns, client.Preconditions{UID: &ns.UID, ResourceVersion: &ns.ResourceVersion})
		if apierrors.IsConflict(err) {
			logger.Info("namespace changed before it could be reaped; evaluating again", "namespace", ns.Name)
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		if err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(&ns, corev1.EventTypeNormal, "Reaped", "deleting namespace expired at %s", result.Expiry.Format(time.RFC3339))
		}
		logger.Info("reaped namespace", "namespace", ns.Name, "expiredAt", result.Expiry)
		return ctrl.Result{}, nil

	case ttl.Warn:
		if r.Recorder != nil {
			r.Recorder.Eventf(&ns, corev1.EventTypeWarning, "ReapWarning", "namespace will be deleted at %s", result.Expiry.Format(time.RFC3339))
		}
		logger.Info("namespace nearing expiry", "namespace", ns.Name, "expiresAt", result.Expiry)
		return ctrl.Result{RequeueAfter: requeueAfter(result.Next)}, nil

	default:
		if result.Next.IsZero() {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{RequeueAfter: requeueAfter(result.Next)}, nil
	}
}

func requeueAfter(next time.Time) time.Duration {
	d := time.Until(next)
	if d < time.Second {
		return time.Second
	}
	return d
}

// SetupWithManager registers the TTL reaper with the manager.
func (r *TTLReaperReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Namespace{}).
		Complete(r)
}
