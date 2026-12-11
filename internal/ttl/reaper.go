// Package ttl implements opt-in namespace expiry.
package ttl

import (
	"errors"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ExpiresAtAnnotation marks a namespace for reaping. The value is RFC3339.
const ExpiresAtAnnotation = "alidade.ridgwaysystems.org/expires-at"

// OwnerAnnotation records who owns an ephemeral namespace.
const OwnerAnnotation = "alidade.ridgwaysystems.org/owner"

// ErrNoExpiry indicates that an object has no expiry annotation.
var ErrNoExpiry = errors.New("namespace has no expiry annotation")

// Expiry returns the object's parsed expiry annotation. It returns ErrNoExpiry
// when the annotation is absent.
func Expiry(obj metav1.Object) (time.Time, error) {
	raw := obj.GetAnnotations()[ExpiresAtAnnotation]
	if raw == "" {
		return time.Time{}, ErrNoExpiry
	}
	expiry, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse %s: %w", ExpiresAtAnnotation, err)
	}
	return expiry.UTC(), nil
}

// ParseDuration parses a positive duration such as "24h" or "90m".
func ParseDuration(raw string) (time.Duration, error) {
	duration, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse duration %q: %w", raw, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("duration must be positive, got %q", raw)
	}
	return duration, nil
}

// ParseExpiry parses an absolute expiry as RFC3339 or YYYY-MM-DD (midnight UTC).
func ParseExpiry(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if expiry, err := time.Parse(layout, raw); err == nil {
			return expiry.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("parse expiry %q: expected RFC3339 or YYYY-MM-DD", raw)
}

// Decision is the action the reaper should take for a namespace.
type Decision int

const (
	// Ignore means the namespace has no TTL or is outside the warning window.
	Ignore Decision = iota
	// Warn means the namespace is inside the warning window but not expired.
	Warn
	// Reap means the namespace is at or past its expiry.
	Reap
)

// Result describes the reaper decision and when to evaluate again.
type Result struct {
	Decision Decision
	Expiry   time.Time
	Next     time.Time
}

// Evaluate inspects the expiry annotation and decides what the reaper should do.
// A missing annotation yields Ignore with a zero Next time. A malformed
// annotation returns an error. Next is the start of the warning window for a
// namespace before that window, or the expiry for a namespace already inside
// it.
func Evaluate(obj metav1.Object, now time.Time, warningLead time.Duration) (Result, error) {
	raw := obj.GetAnnotations()[ExpiresAtAnnotation]
	if raw == "" {
		return Result{}, nil
	}

	expiry, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return Result{}, fmt.Errorf("parse %s: %w", ExpiresAtAnnotation, err)
	}
	if warningLead < 0 {
		warningLead = 0
	}
	warnAt := expiry.Add(-warningLead)

	switch {
	case !now.Before(expiry):
		return Result{Decision: Reap, Expiry: expiry}, nil
	case !now.Before(warnAt):
		return Result{Decision: Warn, Expiry: expiry, Next: expiry}, nil
	default:
		return Result{Decision: Ignore, Expiry: expiry, Next: warnAt}, nil
	}
}

// Expired reports whether the object's TTL has passed. Objects without the
// annotation are never considered expired.
func Expired(obj metav1.Object, now time.Time) (bool, error) {
	result, err := Evaluate(obj, now, 0)
	if err != nil {
		return false, err
	}
	return result.Decision == Reap, nil
}
