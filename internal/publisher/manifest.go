package publisher

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/forgejo"
)

const (
	// ManifestPathAnnotation points at the file that owns a workload.
	ManifestPathAnnotation = "alidade.ridgwaysystems.org/manifest-path"

	maxSearchFiles   = 10000
	maxSearchBytes   = 50 << 20
	maxManifestBytes = 1 << 20
)

// ErrManifestNotFound means no unique source file matched the workload.
var ErrManifestNotFound = errors.New("manifest not found")

// ErrManifestAmbiguous means more than one source file matched the workload.
var ErrManifestAmbiguous = errors.New("manifest ambiguous")

// AmbiguousError lists the files that matched a workload.
type AmbiguousError struct {
	Candidates []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%s: %s", ErrManifestAmbiguous, strings.Join(e.Candidates, ", "))
}

func (e *AmbiguousError) Unwrap() error { return ErrManifestAmbiguous }

// Target identifies a workload in a repository.
type Target struct {
	Group     string
	Kind      string
	Namespace string
	Name      string
}

// TargetFor returns the manifest target for a recommendation.
func TargetFor(rec *alidadev1alpha1.RightsizingRecommendation) Target {
	return Target{
		Group:     "apps",
		Kind:      rec.Spec.Target.Kind,
		Namespace: rec.Spec.Target.Namespace,
		Name:      rec.Spec.Target.Name,
	}
}

// Manifest is a resolved repository file.
type Manifest struct {
	Path    string
	SHA     string
	Content []byte
}

// ManifestClient is the subset of the Forgejo client used for discovery.
type ManifestClient interface {
	Archive(ctx context.Context, ref string) ([]byte, error)
	GetFile(ctx context.Context, path, ref string) (forgejo.File, error)
}

// Resolve finds the file that owns live, preferring its manifest-path
// annotation and falling back to a repository archive search.
func Resolve(ctx context.Context, client ManifestClient, root, ref string, live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) (Manifest, error) {
	target := TargetFor(rec)

	if raw := strings.TrimSpace(live.Annotations[ManifestPathAnnotation]); raw != "" {
		filePath, err := cleanRepoPath(raw)
		if err != nil {
			return Manifest{}, err
		}
		if !underRoot(filePath, root) {
			return Manifest{}, fmt.Errorf("manifest path %q is outside %q", filePath, root)
		}
		file, err := client.GetFile(ctx, filePath, ref)
		if err != nil {
			return Manifest{}, fmt.Errorf("read manifest %s: %w", filePath, err)
		}
		return Manifest{Path: filePath, SHA: file.SHA, Content: file.Content}, nil
	}

	archive, err := client.Archive(ctx, ref)
	if err != nil {
		return Manifest{}, fmt.Errorf("download repository archive: %w", err)
	}
	found, err := findInArchive(archive, root, target)
	if err != nil {
		return Manifest{}, err
	}
	file, err := client.GetFile(ctx, found, ref)
	if err != nil {
		return Manifest{}, fmt.Errorf("read manifest %s: %w", found, err)
	}
	return Manifest{Path: found, SHA: file.SHA, Content: file.Content}, nil
}

// Render patches the selected Deployment document with the recommendation's
// CPU and memory targets. Only the target document is re-serialized.
func Render(manifest []byte, live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) ([]byte, error) {
	docs, err := parseDocuments(manifest)
	if err != nil {
		return nil, err
	}

	index, err := selectDocument(docs, TargetFor(rec), true)
	if err != nil {
		return nil, err
	}
	if err := patchDeployment(&docs[index].node, live, rec); err != nil {
		return nil, err
	}

	encoded, err := yaml.Marshal(&docs[index].node)
	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}
	docs[index].raw = string(encoded)
	return joinDocuments(docs), nil
}

type yamlDocument struct {
	raw  string
	node yaml.Node
}

func parseDocuments(raw []byte) ([]yamlDocument, error) {
	chunks := splitDocuments(raw)
	docs := make([]yamlDocument, 0, len(chunks))
	for _, chunk := range chunks {
		if strings.TrimSpace(chunk) == "" {
			continue
		}
		var node yaml.Node
		if err := yaml.Unmarshal([]byte(chunk), &node); err != nil {
			return nil, fmt.Errorf("parse manifest: %w", err)
		}
		docs = append(docs, yamlDocument{raw: chunk, node: node})
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("manifest is empty")
	}
	return docs, nil
}

func splitDocuments(raw []byte) []string {
	lines := strings.SplitAfter(string(raw), "\n")
	docs := make([]string, 0, 2)
	var current strings.Builder
	for _, line := range lines {
		if strings.TrimSpace(line) == "---" {
			docs = append(docs, current.String())
			current.Reset()
			continue
		}
		current.WriteString(line)
	}
	docs = append(docs, current.String())
	return docs
}

func joinDocuments(docs []yamlDocument) []byte {
	var out strings.Builder
	first := true
	for _, doc := range docs {
		body := strings.TrimSpace(doc.raw)
		if body == "" {
			continue
		}
		if !first {
			out.WriteString("---\n")
		}
		out.WriteString(strings.TrimRight(doc.raw, "\n"))
		out.WriteString("\n")
		first = false
	}
	return []byte(out.String())
}

func selectDocument(docs []yamlDocument, target Target, allowSingleKind bool) (int, error) {
	var exact []int
	var named []int
	var sameKind []int
	for i := range docs {
		identity, ok := documentIdentity(&docs[i].node)
		if !ok {
			continue
		}
		if identity.Group == target.Group && identity.Kind == target.Kind && identity.Name == target.Name {
			if identity.Namespace == target.Namespace {
				exact = append(exact, i)
			} else if identity.Namespace == "" {
				// Kustomize patches may omit the namespace.
				named = append(named, i)
			}
		}
		if identity.Group == target.Group && identity.Kind == target.Kind {
			sameKind = append(sameKind, i)
		}
	}

	switch {
	case len(exact) == 1:
		return exact[0], nil
	case len(exact) > 1:
		return -1, &AmbiguousError{Candidates: documentNames(docs, exact)}
	case len(named) == 1:
		return named[0], nil
	case len(named) > 1:
		return -1, &AmbiguousError{Candidates: documentNames(docs, named)}
	case allowSingleKind && len(sameKind) == 1:
		return sameKind[0], nil
	case allowSingleKind && len(sameKind) > 1:
		return -1, &AmbiguousError{Candidates: documentNames(docs, sameKind)}
	default:
		return -1, ErrManifestNotFound
	}
}

func documentNames(docs []yamlDocument, indexes []int) []string {
	names := make([]string, 0, len(indexes))
	for _, i := range indexes {
		identity, _ := documentIdentity(&docs[i].node)
		names = append(names, fmt.Sprintf("%s/%s", identity.Namespace, identity.Name))
	}
	return names
}

type identity struct {
	Group     string
	Kind      string
	Namespace string
	Name      string
}

func documentIdentity(node *yaml.Node) (identity, bool) {
	var meta struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			Name      string `yaml:"name"`
			Namespace string `yaml:"namespace"`
		} `yaml:"metadata"`
	}
	if err := node.Decode(&meta); err != nil {
		return identity{}, false
	}
	if meta.Kind == "" || meta.Metadata.Name == "" {
		return identity{}, false
	}
	group := ""
	if i := strings.Index(meta.APIVersion, "/"); i >= 0 {
		group = meta.APIVersion[:i]
	}
	return identity{
		Group:     group,
		Kind:      meta.Kind,
		Namespace: meta.Metadata.Namespace,
		Name:      meta.Metadata.Name,
	}, true
}

func patchDeployment(node *yaml.Node, live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) error {
	containers := findPath(node, "spec", "template", "spec", "containers")
	if containers == nil || containers.Kind != yaml.SequenceNode {
		return fmt.Errorf("deployment has no spec.template.spec.containers")
	}

	liveByName := make(map[string]corev1.Container, len(live.Spec.Template.Spec.Containers))
	for _, c := range live.Spec.Template.Spec.Containers {
		liveByName[c.Name] = c
	}

	patched := 0
	for _, item := range containers.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		name := mappingString(item, "name")
		liveContainer, ok := liveByName[name]
		if !ok {
			continue
		}
		liveCPU, liveMem := containerRequests(liveContainer)
		if liveCPU == 0 && liveMem == 0 {
			continue
		}

		cpu := scalePart(liveCPU, rec.Spec.Recommended.CPUMilli, rec.Spec.Current.CPUMilli)
		mem := scalePart(liveMem, rec.Spec.Recommended.MemoryBytes, rec.Spec.Current.MemoryBytes)
		setContainerRequests(item, cpu, mem)
		patched++
	}
	if patched == 0 {
		return fmt.Errorf("no matching containers found in manifest")
	}
	return nil
}

func containerRequests(c corev1.Container) (cpuMilli, memBytes int64) {
	if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
		cpuMilli = q.MilliValue()
	}
	if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
		memBytes = q.Value()
	}
	return cpuMilli, memBytes
}

func scalePart(part, recommended, current int64) int64 {
	if current <= 0 {
		return part
	}
	return (part*recommended + current/2) / current
}

func setContainerRequests(container *yaml.Node, cpuMilli, memBytes int64) {
	resources := ensureMapping(container, "resources")
	requests := ensureMapping(resources, "requests")
	setScalar(requests, "cpu", resource.NewMilliQuantity(cpuMilli, resource.DecimalSI).String())
	setScalar(requests, "memory", resource.NewQuantity(memBytes, resource.BinarySI).String())
}

func findPath(node *yaml.Node, keys ...string) *yaml.Node {
	current := node
	for _, key := range keys {
		if current.Kind == yaml.DocumentNode && len(current.Content) > 0 {
			current = current.Content[0]
		}
		current = mappingValue(current, key)
		if current == nil {
			return nil
		}
	}
	return current
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func mappingString(node *yaml.Node, key string) string {
	value := mappingValue(node, key)
	if value == nil || value.Kind != yaml.ScalarNode {
		return ""
	}
	return value.Value
}

func ensureMapping(node *yaml.Node, key string) *yaml.Node {
	if existing := mappingValue(node, key); existing != nil {
		if existing.Kind != yaml.MappingNode {
			existing.Kind = yaml.MappingNode
			existing.Tag = "!!map"
			existing.Content = nil
		}
		return existing
	}
	value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
	return value
}

func setScalar(node *yaml.Node, key, value string) {
	if existing := mappingValue(node, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = "!!str"
		existing.Value = value
		existing.Style = 0
		existing.Content = nil
		existing.Alias = nil
		return
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	)
}

func findInArchive(archive []byte, root string, target Target) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", fmt.Errorf("read repository archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	prefix := ""
	files := 0
	total := int64(0)
	var candidates []string

	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read repository archive: %w", err)
		}
		rawName := strings.TrimPrefix(header.Name, "./")
		if prefix == "" {
			if i := strings.IndexByte(rawName, '/'); i > 0 {
				prefix = rawName[:i+1]
			}
		}
		name := strings.TrimPrefix(path.Clean(rawName), "./")
		name = strings.TrimPrefix(name, prefix)
		if header.Typeflag != tar.TypeReg || name == "" {
			continue
		}
		if !underRoot(name, root) || !isYAML(name) || ignoredPath(name) {
			continue
		}
		if header.Size < 0 {
			return "", fmt.Errorf("manifest %s has an invalid size", name)
		}
		if header.Size > maxManifestBytes {
			return "", fmt.Errorf("manifest %s exceeds %d bytes", name, maxManifestBytes)
		}

		files++
		if files > maxSearchFiles {
			return "", fmt.Errorf("repository search exceeds %d files", maxSearchFiles)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes+1))
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		total += int64(len(data))
		if total > maxSearchBytes {
			return "", fmt.Errorf("repository search exceeds %d bytes", maxSearchBytes)
		}

		docs, err := parseDocuments(data)
		if err != nil {
			continue
		}
		for i := range docs {
			identity, ok := documentIdentity(&docs[i].node)
			if ok && identity.Group == target.Group && identity.Kind == target.Kind &&
				identity.Namespace == target.Namespace && identity.Name == target.Name {
				candidates = append(candidates, name)
				break
			}
		}
	}

	switch len(candidates) {
	case 0:
		return "", ErrManifestNotFound
	case 1:
		return candidates[0], nil
	default:
		return "", &AmbiguousError{Candidates: candidates}
	}
}

func cleanRepoPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("manifest path is empty")
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return "", fmt.Errorf("manifest path %q must be relative", raw)
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("manifest path %q escapes the repository", raw)
	}
	return clean, nil
}

func underRoot(filePath, root string) bool {
	root = strings.Trim(path.Clean(strings.TrimSpace(root)), "/")
	if root == "" || root == "." {
		return true
	}
	return filePath == root || strings.HasPrefix(filePath, root+"/")
}

func isYAML(name string) bool {
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}

func ignoredPath(name string) bool {
	parts := strings.Split(name, "/")
	for _, part := range parts {
		switch part {
		case ".git", "vendor", "node_modules", "dist":
			return true
		}
	}
	return false
}
