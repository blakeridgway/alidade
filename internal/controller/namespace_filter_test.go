package controller

import "testing"

func TestNamespaceIgnored(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		extra     []string
		want      bool
	}{
		{name: "kube-system default", namespace: "kube-system", want: true},
		{name: "kube-public default", namespace: "kube-public", want: true},
		{name: "kube-node-lease default", namespace: "kube-node-lease", want: true},
		{name: "alidade-system default", namespace: "alidade-system", want: true},
		{name: "application namespace", namespace: "payments"},
		{name: "extra ignored", namespace: "monitoring", extra: []string{"monitoring"}, want: true},
		{name: "extra does not affect others", namespace: "payments", extra: []string{"monitoring"}},
		{name: "empty extra entry", namespace: "payments", extra: []string{""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := namespaceIgnored(tt.namespace, tt.extra); got != tt.want {
				t.Fatalf("namespaceIgnored(%q, %v) = %v, want %v", tt.namespace, tt.extra, got, tt.want)
			}
		})
	}
}
