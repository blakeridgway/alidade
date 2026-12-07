package controller

import "slices"

// defaultIgnoredNamespaces are never considered for recommendations.
var defaultIgnoredNamespaces = []string{
	"kube-system",
	"kube-public",
	"kube-node-lease",
	"alidade-system",
}

// namespaceIgnored reports whether a namespace is on the built-in ignore list
// or in the policy's extra ignores.
func namespaceIgnored(namespace string, extra []string) bool {
	return slices.Contains(defaultIgnoredNamespaces, namespace) ||
		slices.Contains(extra, namespace)
}
