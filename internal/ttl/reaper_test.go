package ttl

import (
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestExpired(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		ann  map[string]string
		want bool
	}{
		{name: "no annotation", ann: nil, want: false},
		{name: "future", ann: map[string]string{ExpiresAtAnnotation: "2026-12-06T00:00:00Z"}, want: false},
		{name: "past", ann: map[string]string{ExpiresAtAnnotation: "2026-12-04T00:00:00Z"}, want: true},
		{name: "exactly now", ann: map[string]string{ExpiresAtAnnotation: "2026-12-05T12:00:00Z"}, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj := &metav1.ObjectMeta{Annotations: tc.ann}
			got, err := Expired(obj, now)
			if err != nil {
				t.Fatalf("Expired: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Expired = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExpiredRejectsBadTimestamp(t *testing.T) {
	obj := &metav1.ObjectMeta{Annotations: map[string]string{ExpiresAtAnnotation: "tomorrow"}}
	if _, err := Expired(obj, time.Now()); err == nil {
		t.Fatal("expected error for malformed timestamp")
	}
}

func TestEvaluate(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	lead := time.Hour
	expiry := now.Add(2 * time.Hour)

	tests := []struct {
		name     string
		ann      map[string]string
		now      time.Time
		want     Decision
		wantNext time.Time
	}{
		{name: "no annotation", ann: nil, now: now},
		{
			name:     "before warning window",
			ann:      map[string]string{ExpiresAtAnnotation: expiry.Format(time.RFC3339)},
			now:      now,
			want:     Ignore,
			wantNext: expiry.Add(-lead),
		},
		{
			name:     "at warning threshold",
			ann:      map[string]string{ExpiresAtAnnotation: expiry.Format(time.RFC3339)},
			now:      expiry.Add(-lead),
			want:     Warn,
			wantNext: expiry,
		},
		{
			name:     "inside warning window",
			ann:      map[string]string{ExpiresAtAnnotation: expiry.Format(time.RFC3339)},
			now:      expiry.Add(-30 * time.Minute),
			want:     Warn,
			wantNext: expiry,
		},
		{
			name: "at expiry",
			ann:  map[string]string{ExpiresAtAnnotation: expiry.Format(time.RFC3339)},
			now:  expiry,
			want: Reap,
		},
		{
			name: "after expiry",
			ann:  map[string]string{ExpiresAtAnnotation: expiry.Format(time.RFC3339)},
			now:  expiry.Add(time.Minute),
			want: Reap,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj := &metav1.ObjectMeta{Annotations: tc.ann}
			got, err := Evaluate(obj, tc.now, lead)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if got.Decision != tc.want {
				t.Fatalf("Decision = %v, want %v", got.Decision, tc.want)
			}
			if !got.Next.Equal(tc.wantNext) {
				t.Fatalf("Next = %v, want %v", got.Next, tc.wantNext)
			}
		})
	}
}

func TestEvaluateRejectsBadTimestamp(t *testing.T) {
	obj := &metav1.ObjectMeta{Annotations: map[string]string{ExpiresAtAnnotation: "tomorrow"}}
	if _, err := Evaluate(obj, time.Now(), time.Hour); err == nil {
		t.Fatal("expected error for malformed timestamp")
	}
}

func TestExpiry(t *testing.T) {
	t.Run("parses and normalizes to UTC", func(t *testing.T) {
		obj := &metav1.ObjectMeta{Annotations: map[string]string{
			ExpiresAtAnnotation: "2026-12-31T23:59:59+02:00",
		}}
		got, err := Expiry(obj)
		if err != nil {
			t.Fatalf("Expiry: %v", err)
		}
		want := time.Date(2026, 12, 31, 21, 59, 59, 0, time.UTC)
		if !got.Equal(want) {
			t.Fatalf("Expiry = %v, want %v", got, want)
		}
	})

	t.Run("missing annotation", func(t *testing.T) {
		if _, err := Expiry(&metav1.ObjectMeta{}); !errors.Is(err, ErrNoExpiry) {
			t.Fatalf("Expiry error = %v, want ErrNoExpiry", err)
		}
	})

	t.Run("malformed annotation", func(t *testing.T) {
		obj := &metav1.ObjectMeta{Annotations: map[string]string{ExpiresAtAnnotation: "tomorrow"}}
		if _, err := Expiry(obj); err == nil {
			t.Fatal("expected error for malformed timestamp")
		}
	})
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{name: "hours", raw: "24h", want: 24 * time.Hour},
		{name: "compound", raw: "1h30m", want: 90 * time.Minute},
		{name: "zero", raw: "0s", wantErr: true},
		{name: "negative", raw: "-1h", wantErr: true},
		{name: "garbage", raw: "tomorrow", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDuration(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseDuration(%q) = %v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDuration(%q): %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseDuration(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseExpiry(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    time.Time
		wantErr bool
	}{
		{
			name: "RFC3339 UTC",
			raw:  "2026-12-31T23:59:59Z",
			want: time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC),
		},
		{
			name: "RFC3339 offset",
			raw:  "2026-12-31T23:59:59+02:00",
			want: time.Date(2026, 12, 31, 21, 59, 59, 0, time.UTC),
		},
		{
			name: "date only",
			raw:  "2026-12-31",
			want: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
		},
		{name: "missing zone", raw: "2026-12-31T23:59:59", wantErr: true},
		{name: "garbage", raw: "tomorrow", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseExpiry(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseExpiry(%q) = %v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseExpiry(%q): %v", tc.raw, err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("ParseExpiry(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}
