package publisher

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"path"
	"slices"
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
// CPU and memory targets. Existing values are replaced in place so the diff
// shows only them; the document is re-serialized only when a request has to be
// added. Everything outside the document is preserved byte for byte, and the
// manifest is returned unchanged when it already has the target values.
func Render(manifest []byte, live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) ([]byte, error) {
	docs, err := parseDocuments(manifest)
	if err != nil {
		return nil, err
	}

	index, err := selectDocument(docs, TargetFor(rec), true)
	if err != nil {
		return nil, err
	}
	doc := &docs[index]
	edits, err := patchDeployment(&doc.node, live, rec)
	if err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return manifest, nil
	}

	if raw, ok := editInPlace(doc.raw, edits); ok {
		doc.raw = raw
	} else if doc.raw, err = reserialize(doc); err != nil {
		return nil, err
	}
	return joinDocuments(docs), nil
}

// yamlDocument is one document of a stream. Concatenating marker and raw for
// every document reproduces the stream exactly.
type yamlDocument struct {
	marker string // the "---" line that opens the document, if any
	raw    string
	node   yaml.Node
}

func parseDocuments(raw []byte) ([]yamlDocument, error) {
	docs := splitDocuments(raw)
	empty := true
	for i := range docs {
		if strings.TrimSpace(docs[i].raw) == "" {
			continue
		}
		empty = false
		decoder := yaml.NewDecoder(strings.NewReader(docs[i].raw))
		if err := decoder.Decode(&docs[i].node); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("parse manifest: %w", err)
		}
		// A second document here would be dropped when the first is rewritten.
		if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("parse manifest: documents must be separated by a --- line")
		}
	}
	if empty {
		return nil, fmt.Errorf("manifest is empty")
	}
	return docs, nil
}

func splitDocuments(raw []byte) []yamlDocument {
	docs := make([]yamlDocument, 1, 2)
	var body strings.Builder
	for line := range strings.Lines(string(raw)) {
		if isDocumentMarker(line) {
			docs[len(docs)-1].raw = body.String()
			body.Reset()
			docs = append(docs, yamlDocument{marker: line})
			continue
		}
		body.WriteString(line)
	}
	docs[len(docs)-1].raw = body.String()
	return docs
}

// isDocumentMarker reports whether line is a "---" at column zero, optionally
// followed by a comment. An indented "---" is block scalar content.
func isDocumentMarker(line string) bool {
	rest, ok := strings.CutPrefix(line, "---")
	if !ok {
		return false
	}
	comment := strings.TrimSpace(rest)
	return comment == "" || (strings.HasPrefix(comment, "#") && !strings.HasPrefix(rest, "#"))
}

func joinDocuments(docs []yamlDocument) []byte {
	var out strings.Builder
	for _, doc := range docs {
		out.WriteString(doc.marker)
		out.WriteString(doc.raw)
	}
	return []byte(out.String())
}

// scalarEdit is the replacement of one YAML scalar. A zero line means the
// scalar is new and has no position in the source.
type scalarEdit struct {
	line, column int
	style        yaml.Style
	from, to     string
}

// editInPlace applies edits to raw. It reports false when any edit has no
// exact source position, in which case the document must be re-serialized.
func editInPlace(raw string, edits []scalarEdit) (string, bool) {
	lines := slices.Collect(strings.Lines(raw))
	// Work backwards so that earlier columns on a shared line stay valid.
	edits = slices.Clone(edits)
	slices.SortFunc(edits, func(a, b scalarEdit) int {
		return cmp.Or(cmp.Compare(b.line, a.line), cmp.Compare(b.column, a.column))
	})
	for _, edit := range edits {
		if edit.line < 1 || edit.line > len(lines) {
			return "", false
		}
		quote := ""
		switch edit.style {
		case 0:
		case yaml.DoubleQuotedStyle:
			quote = `"`
		case yaml.SingleQuotedStyle:
			quote = "'"
		default:
			return "", false
		}
		line := []rune(lines[edit.line-1])
		if edit.column < 1 || edit.column > len(line) {
			return "", false
		}
		before, after := string(line[:edit.column-1]), string(line[edit.column-1:])
		rest, ok := strings.CutPrefix(after, quote+edit.from+quote)
		if !ok {
			return "", false
		}
		lines[edit.line-1] = before + quote + edit.to + quote + rest
	}
	return strings.Join(lines, ""), true
}

func reserialize(doc *yamlDocument) (string, error) {
	var out strings.Builder
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&doc.node); err != nil {
		return "", fmt.Errorf("encode manifest: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return "", fmt.Errorf("encode manifest: %w", err)
	}
	trailing := doc.raw[len(strings.TrimRight(doc.raw, "\n")):]
	return strings.TrimRight(out.String(), "\n") + trailing, nil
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

// patchDeployment updates node and returns the edits it made.
func patchDeployment(node *yaml.Node, live *appsv1.Deployment, rec *alidadev1alpha1.RightsizingRecommendation) ([]scalarEdit, error) {
	containers := findPath(node, "spec", "template", "spec", "containers")
	if containers == nil || containers.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("deployment has no spec.template.spec.containers")
	}

	liveByName := make(map[string]corev1.Container, len(live.Spec.Template.Spec.Containers))
	for _, c := range live.Spec.Template.Spec.Containers {
		liveByName[c.Name] = c
	}

	// Scale from the live totals, not rec.Spec.Current: if the workload changed
	// since the recommendation was written, the result must still add up to the
	// recommended total.
	totalCPU, totalMem := DeploymentRequests(live)
	minCPU := MinCPURequest(live)
	cutCPU := needsCut(totalCPU, rec.Spec.Current.CPUMilli, rec.Spec.Recommended.CPUMilli)
	cutMem := needsCut(totalMem, rec.Spec.Current.MemoryBytes, rec.Spec.Recommended.MemoryBytes)

	var edits []scalarEdit
	matched := false
	for _, item := range containers.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		liveContainer, ok := liveByName[mappingString(item, "name")]
		if !ok {
			continue
		}
		liveCPU, liveMem := containerRequests(liveContainer)
		if liveCPU == 0 && liveMem == 0 {
			continue
		}
		matched = true

		// A resource the container does not request stays unset.
		if cutCPU && liveCPU > 0 {
			target := resource.NewMilliQuantity(cpuShare(liveCPU, rec.Spec.Recommended.CPUMilli, totalCPU, minCPU), resource.DecimalSI)
			edit, err := setRequest(item, "cpu", target)
			if err != nil {
				return nil, err
			}
			edits = append(edits, edit...)
		}
		if cutMem && liveMem > 0 {
			target := resource.NewQuantity(scalePart(liveMem, rec.Spec.Recommended.MemoryBytes, totalMem), resource.BinarySI)
			edit, err := setRequest(item, "memory", target)
			if err != nil {
				return nil, err
			}
			edits = append(edits, edit...)
		}
	}
	if !matched {
		return nil, fmt.Errorf("no matching containers found in manifest")
	}
	return edits, nil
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

// cpuShare returns one container's share of the recommended CPU. Each container
// gets its minimum first and the rest is split in proportion to what it requests
// above that. A recommendation below the minimum total is split as it is.
func cpuShare(part, recommended, total, minTotal int64) int64 {
	if recommended < minTotal {
		return scalePart(part, recommended, total)
	}
	base := min(part, minCPUMilli)
	return base + scalePart(part-base, recommended-minTotal, total-minTotal)
}

// scalePart returns part's share of recommended, where part is one container's
// contribution to total. It rounds down so the shares never exceed recommended,
// and uses a 128-bit product because multiplying two byte counts overflows
// int64 from about 3Gi.
func scalePart(part, recommended, total int64) int64 {
	if part <= 0 || part > total || recommended < 0 {
		return part
	}
	hi, lo := bits.Mul64(uint64(part), uint64(recommended))
	share, _ := bits.Div64(hi, lo, uint64(total))
	return int64(share)
}

// setRequest sets one resource request on a container. It returns no edit when
// the manifest already has an equal quantity.
func setRequest(container *yaml.Node, name string, target *resource.Quantity) ([]scalarEdit, error) {
	resources, err := ensureMapping(container, "resources")
	if err != nil {
		return nil, err
	}
	requests, err := ensureMapping(resources, "requests")
	if err != nil {
		return nil, err
	}

	edit := scalarEdit{to: target.String()}
	if existing := mappingValue(requests, name); existing != nil && existing.Kind == yaml.ScalarNode {
		if q, err := resource.ParseQuantity(existing.Value); err == nil && q.Cmp(*target) == 0 {
			return nil, nil
		}
		edit.line, edit.column = existing.Line, existing.Column
		edit.style, edit.from = existing.Style, existing.Value
	}
	setScalar(requests, name, edit.to)
	return []scalarEdit{edit}, nil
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

// ensureMapping returns the mapping stored under key, creating it when it is
// absent or null. Anything else, such as an alias, is an error: replacing it
// would discard settings the manifest shares with other containers.
func ensureMapping(node *yaml.Node, key string) (*yaml.Node, error) {
	existing := mappingValue(node, key)
	switch {
	case existing == nil:
		value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
		return value, nil
	case existing.Kind == yaml.MappingNode:
		return existing, nil
	case existing.Kind == yaml.ScalarNode && existing.Tag == "!!null":
		existing.Kind, existing.Tag, existing.Value, existing.Style = yaml.MappingNode, "!!map", "", 0
		return existing, nil
	default:
		return nil, fmt.Errorf("line %d: %s is not a plain mapping and cannot be patched", existing.Line, key)
	}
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
