package promql

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuery(t *testing.T) {
	const query = `sum(rate(container_cpu_usage_seconds_total{namespace="apps"}[5m]))`
	const success = `{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"42.5"]}]}}`

	tests := []struct {
		name   string
		status int
		body   string
		want   float64
		err    string
	}{
		{name: "success", status: http.StatusOK, body: success, want: 42.5},
		{name: "empty result", status: http.StatusOK, body: `{"status":"success","data":{"resultType":"vector","result":[]}}`, err: ErrNoData.Error()},
		{name: "NaN sample", status: http.StatusOK, body: `{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"NaN"]}]}}`, err: ErrNoData.Error()},
		{name: "malformed JSON", status: http.StatusOK, body: `{"status":!}`, err: "invalid character"},
		{name: "non-200 response", status: http.StatusServiceUnavailable, body: success, err: "503 Service Unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/query" {
					t.Errorf("request = %s %s, want GET /api/v1/query", r.Method, r.URL.Path)
				}
				if got := r.URL.Query().Get("query"); got != query {
					t.Errorf("query = %q, want %q", got, query)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()

			got, err := New(server.URL).Query(t.Context(), query)
			if tt.err == "" && err != nil {
				t.Fatalf("Query: %v", err)
			}
			if tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)) {
				t.Fatalf("Query error = %v, want it to contain %q", err, tt.err)
			}
			if got != tt.want {
				t.Errorf("Query = %v, want %v", got, tt.want)
			}
		})
	}
}
