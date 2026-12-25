# Manifest location

This document defines how the Forgejo PR publisher finds the file that owns a
workload. The implementation lives in `internal/publisher`.

## Problem

A `RightsizingRecommendation` identifies a workload by kind, namespace, and
name. To propose a change, the publisher needs the file in
`CostPolicy.spec.gitops.repository` that defines that workload. Finding the
wrong file, or editing one that Argo CD or Flux does not use, produces a PR that
silently does nothing.

The live object is not enough. A workload can be:

- the only document in its file, or one of several documents;
- defined in a Kustomize base and modified in an overlay;
- rendered from a Helm chart, where no single file contains the object;
- renamed by `namePrefix` or `nameSuffix` before it reaches the cluster.

Guessing from the workload name is unsafe. The publisher fails closed when it
cannot identify exactly one file.

## Decision

1. Prefer an explicit annotation on the workload:
   `alidade.ridgwaysystems.org/manifest-path`.
2. If the annotation is absent, search `CostPolicy.spec.gitops.path` for a
   manifest whose object identity matches the workload exactly.
3. Require exactly one match. Never guess among candidates.
4. Treat Helm-managed workloads as advisory-only in v0.2; do not patch chart
   templates.

## The annotation

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
  annotations:
    alidade.ridgwaysystems.org/manifest-path: clusters/prod/apps/api/deployment.yaml
```

`alidade.ridgwaysystems.org/manifest-path` is a slash-separated path relative
to the repository root. The prefix is the same as the CRD group, so annotations,
labels, and API types share one identifier. It must be inside `spec.gitops.path`
when that field is set. Leading
slashes, `..` segments, absolute paths, and symlinks that escape the root are
rejected.

Set the annotation in the source manifest, not with `kubectl annotate`. A live
annotation that is not in Git will be removed the next time Argo CD or Flux
syncs the object.

### Resolving an annotated file

The publisher parses every YAML document in the named file and selects the
target:

- a full object matches on group, kind, namespace, and name;
- a Kustomize strategic-merge patch may omit the namespace; it matches on
  group, kind, and name, and the namespace must match when present;
- if the file contains exactly one document of the requested kind, that
  document is the target even when a Kustomize `namePrefix` or `nameSuffix`
  changed the live name (the source name differs from the live name);
- if more than one document of the kind remains, the publisher reports
  `ManifestAmbiguous` and opens no PR. Split the file, or point the annotation
  at an overlay patch that owns the field.

The single-kind rule covers annotated Kustomize bases, where the annotation is
part of the base and the live name is transformed.

## Repository search fallback

When the annotation is missing, the publisher searches the base branch at
`spec.gitops.path` (or the repository root when unset).

### How the search works

1. Download one archive of the base branch and reuse it for the whole publish
   run. The archive is keyed by commit SHA.
2. Walk regular files under the search root with `.yaml` or `.yml` extensions.
   Skip `.git`, submodules, and directories that only contain generated or
   vendored code (`vendor`, `node_modules`, `dist`). Skip symlinks.
3. Parse every document in each file. Files that fail to parse are skipped and
   counted; a chart template with unresolved `{{ ... }}` usually lands here.
4. Index objects by API group, kind, namespace, and name.
5. Match the live workload exactly. Namespace and name are compared after
   Kustomize or Helm transformations, so a workload renamed by `namePrefix`
   will not be found by search.

### Outcomes

| Result | Behavior |
|---|---|
| Exactly one match | Edit that file. |
| No match, no parse errors | `ManifestNotFound`; no PR. |
| No match, some parse errors | `ManifestNotFound`; skipped files are reported. |
| Two or more matches | `ManifestAmbiguous`; no PR, candidates listed in the event. |

Search limits protect against pathological repositories: at most 10,000 YAML
files, 1 MiB per file, and 50 MiB of parsed manifests per run. Exceeding a limit
is an error, not a partial result.

## Multi-document YAML

The publisher edits only the selected document:

- split the stream at document markers (`---` at column zero), which cannot
  appear inside an indented block scalar;
- parse each chunk independently;
- replace existing `cpu` and `memory` values in place, so formatting, comments,
  and key order survive; re-serialize the target document only when a request
  has to be added;
- refuse to patch `resources` or `requests` when it is a YAML alias, because the
  shared settings would be lost;
- rejoin using the original separators, leaving every other document
  byte-for-byte unchanged.

If a formatting change is unavoidable, the PR body names the file and asks the
reviewer to check the diff. The publisher never rewrites unrelated documents.

## Kustomize

Kustomize builds output from bases, overlays, and patches, so the rendered
object may not exist as a file.

- **Base or resource file:** if the workload is defined there, point
  `alidade.ridgwaysystems.org/manifest-path` at it. Editing the base changes
  every overlay that includes it, so prefer an overlay when overlays disagree.
- **Overlay patch:** point the annotation at the patch file. The patch must
  contain `apiVersion`, `kind`, and `metadata.name`; `metadata.namespace` is
  optional. The publisher adds or updates `resources` in that patch, keeping
  the change scoped to one overlay. It only sets requests that the live
  container already has. The patch can set the annotation itself,
  which is how per-overlay paths work when the base is shared:

  ```yaml
  # clusters/prod/patches/api-resources.yaml
  apiVersion: apps/v1
  kind: Deployment
  metadata:
    name: api
    namespace: prod
    annotations:
      alidade.ridgwaysystems.org/manifest-path: clusters/prod/patches/api-resources.yaml
  spec:
    template:
      spec:
        containers:
          - name: api
            resources:
              requests:
                cpu: 500m
                memory: 512Mi
  ```

- **Directory or `kustomization.yaml`:** rejected with
  `PathIsNotManifest`. The publisher does not edit generated output. Run
  `kustomize build` to inspect the result, then annotate the file that owns the
  field.
- **JSON6902 patches:** a JSON patch is an array without `kind` or `name`, so
  it cannot be located by identity. Use a strategic-merge patch for fields the
  publisher may edit, or apply the recommendation by hand.
- **Generators and Helm inflators:** if the object only exists after
  generation, search and annotation cannot locate a source file. Use an
  overlay patch with an explicit annotation.

The fallback search does not run `kustomize build`; it indexes source files
only. For Kustomize repositories, the annotation is the reliable path.

## Helm-managed workloads

A rendered Helm object is owned by a release, not by one file. Templates are
shared across releases, and one template may generate many workloads.

In v0.2 the publisher detects Helm ownership through
`app.kubernetes.io/managed-by: Helm` or the `meta.helm.sh/release-name` and
`meta.helm.sh/release-namespace` annotations, and then:

- does not open a PR;
- records `HelmManaged` on the recommendation and emits an event;
- leaves the recommendation visible for a human to apply through values.

An explicit `alidade.ridgwaysystems.org/manifest-path` does not override this. Editing
`templates/deployment.yaml` would either change every release that uses the
chart or be overwritten by values on the next sync.

A future extension can add an opt-in values mapping, for example an annotation
naming a values file and key path that the publisher may edit. That needs its
own design because chart structures differ; it is out of scope for v0.2.

## Worked examples

### Plain multi-document file

```yaml
# clusters/prod/apps/api.yaml
apiVersion: v1
kind: Service
metadata:
  name: api
  namespace: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: prod
  annotations:
    alidade.ridgwaysystems.org/manifest-path: clusters/prod/apps/api.yaml
spec:
  # ...
```

The annotation resolves to `clusters/prod/apps/api.yaml`. The file has one
`Deployment`, so the publisher edits its `resources` block and leaves the
`Service` untouched. A review of the PR shows a one-document diff.

### Kustomize overlay

The base defines `Deployment/api`. The production overlay includes a patch that
sets `alidade.ridgwaysystems.org/manifest-path` to itself, as shown above. The
live object is `Deployment/prod-api` because of `namePrefix: prod-`. The
annotation still points
at the patch file, and the file has one `Deployment` document, so the publisher
edits that document even though its source name (`api`) differs from the live
name (`prod-api`).

Without the annotation, the fallback search for `Deployment/prod-api` finds
nothing: the source says `api`. This is the documented reason to annotate
Kustomize workloads.

### Fallback search

`clusters/prod/apps/api.yaml` defines `Deployment/prod/api` and carries no
annotation. No other file in the search root defines that identity. The
publisher selects the file. If an identical `Deployment/prod/api` also exists in
`clusters/prod/backup/api.yaml`, the result is `ManifestAmbiguous` and the
publisher asks for an annotation instead of choosing one.

### Helm release

The live object has `app.kubernetes.io/managed-by: Helm` and
`meta.helm.sh/release-name: api`. The publisher reports `HelmManaged`, opens no
PR, and the operator surfaces the recommendation for a human to apply through
the chart's values.

## Error reporting

The publisher reports one of these outcomes on the recommendation and in a
Kubernetes event:

| Outcome | Meaning |
|---|---|
| `Resolved` | Exactly one file; a PR may be opened. |
| `ManifestNotFound` | No file matched; annotate the workload or fix `gitops.path`. |
| `ManifestAmbiguous` | Multiple files matched; point at one with the annotation. |
| `PathIsNotManifest` | Annotation named a directory or `kustomization.yaml`. |
| `PathEscapesRepository` | Annotation path is absolute or contains `..`. |
| `HelmManaged` | Helm owns the workload; no automated patch in v0.2. |
| `InvalidManifest` | The annotated file does not parse or lacks the target object. |

These values are added to `RightsizingRecommendation.status.phase` when the
publisher is implemented; until then the design describes the intended
contract.

## Test plan

The follow-up implementation will use table-driven tests with repository
fixtures:

- annotation wins over a search that would otherwise be ambiguous;
- fallback finds one plain manifest;
- fallback ignores other namespaces;
- duplicate identity returns `ManifestAmbiguous`, not the first path;
- malformed YAML is skipped, and parse errors are reported when nothing
  matches;
- a multi-document file edits only the target document and preserves the
  others;
- a Kustomize patch without `metadata.namespace` resolves by kind and name;
- a Kustomize `namePrefix` workload resolves through its annotation;
- a directory or `kustomization.yaml` path is rejected;
- a Helm-managed workload returns `HelmManaged` even with an annotation;
- absolute paths, `..` segments, and symlink escapes are rejected.

Each test asserts the selected path, the edited document, and the outcome. The
worked examples above double as review cases for the design.
