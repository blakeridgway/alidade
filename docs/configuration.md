# Configuration

Alidade is configured through a cluster-scoped `CostPolicy`. The full sample
lives at [`config/samples/costpolicy.yaml`](../config/samples/costpolicy.yaml).

```yaml
apiVersion: alidade.ridgwaysystems.org/v1alpha1
kind: CostPolicy
metadata:
  name: default
spec:
  prometheusURL: http://prometheus-server.monitoring.svc:9090
  ingestEndpoint: http://alidade-ingest.alidade-system.svc:8090
  lookbackWindow: 168h
  cpuThresholdPercent: 50
  memoryThresholdPercent: 50
  allocationStrategy: requests   # requests | usage
  ignoreNamespaces: [monitoring]
  dryRun: true
  ttlDefault: 72h
  gitops:
    provider: forgejo
    url: https://git.example.com
    repository: platform/deploy
    branch: main
    path: clusters/prod
    tokenSecret: alidade-forgejo
    tokenSecretKey: token
```

## Fields

| Field | Type | Default | Notes |
|---|---|---|---|
| `prometheusURL` | string | — | Prometheus HTTP API base URL; required for recommendations |
| `ingestEndpoint` | string | — | `alidade-ingest` base URL; optional |
| `lookbackWindow` | duration string | `168h` (7d) | Window for P95 usage queries |
| `cpuThresholdPercent` | integer 1–100 | `50` | Utilization below this is over-requested |
| `memoryThresholdPercent` | integer 1–100 | `50` | Utilization below this is over-requested |
| `allocationStrategy` | `requests` or `usage` | `requests` | Reserved; `alidade cost` currently uses request-hours |
| `ignoreNamespaces` | list of strings | `[]` | Adds to the built-in ignore list |
| `dryRun` | boolean | `true` | Suppresses outbound Forgejo writes; recommendations remain advisory |
| `ttlDefault` | duration string | — | Reserved; the reaper uses `alidade.ridgwaysystems.org/expires-at` |
| `gitops` | object | — | Target for the Forgejo publisher |

The built-in ignore list is `kube-system`, `kube-public`, `kube-node-lease`, and
`alidade-system`. Entries in `ignoreNamespaces` are added to that list; they do
not replace it.

## GitOps target

`gitops` configures the Forgejo publisher. The token Secret must live in the
operator namespace (`alidade-system` by default, or the Helm release
namespace). A placeholder manifest is in
[`config/samples/forgejo-secret.yaml`](../config/samples/forgejo-secret.yaml).

Publishing is idempotent: the rendered content hash is part of the branch name
and PR body, an equivalent open PR is reused, and older PRs for the same
workload are closed. The operator also closes the PR once the live requests
meet the recommendation and cleans up open PRs when the recommendation is
deleted. If the base branch already has the recommended values, the phase is
`AwaitingSync` and no PR is opened.

| Field | Notes |
|---|---|
| `provider` | Currently `forgejo` |
| `url` | Base URL of the Forgejo instance |
| `repository` | `owner/name` of the GitOps repository |
| `branch` | Base branch for pull requests |
| `path` | Directory containing the manifests; also the fallback search root |
| `tokenSecret` | Secret in the operator namespace containing the API token |
| `tokenSecretKey` | Key inside that Secret; defaults to `token` |

## Behavior

- The `CostPolicy` is cluster-scoped:

  ```sh
  kubectl get costpolicy
  kubectl get costpolicy default -o yaml
  ```

- If `prometheusURL` is empty, the operator reports `AwaitingPrometheus` and
  does not create recommendations.
- If `ingestEndpoint` is empty, recommendations still work but
  `EstimatedMonthlySavings` is left empty.
- `dryRun` defaults to true. While true, the publisher renders the proposed
  manifest and emits a `DryRun` event but does not create branches, commits, or
  pull requests. Set it to false only when you want outbound writes.
- `allocationStrategy` is reserved. `alidade cost` currently allocates by
  request-hours.
- `ttlDefault` is not used by the reaper yet. The reaper acts only on the
  `alidade.ridgwaysystems.org/expires-at` annotation; set it explicitly on
  ephemeral namespaces. Use `alidade ttl set <namespace> <RFC3339|YYYY-MM-DD>`
  to create or replace it (`YYYY-MM-DD` means midnight UTC), and
  `alidade ttl extend <namespace> <duration>` to add time to an existing
  expiry.
- The reaper's own dry-run and warning window are Helm values
  (`ttlReaper.dryRun` and `ttlReaper.warningLead`), not part of this CRD.
- The publisher locates a workload by its
  `alidade.ridgwaysystems.org/manifest-path` annotation first, then by
  searching `gitops.path` for exactly one identity match. Helm-managed
  workloads are advisory-only in v0.2. See
  [manifest-location.md](manifest-location.md).
- Publishing runs only when `gitops.provider` is set. The operator reads the
  token from `gitops.tokenSecret` in its own namespace and never mutates the
  live workload.
- The operator treats missing Prometheus data as neutral: it uses the current
  request rather than recommending a cut.
- CPU and memory are judged separately. A resource at or above its threshold
  keeps its current request, and a recommendation never raises a request.
- A recommendation leaves at least 10m CPU for each container that requests CPU,
  even when the workload is idle. A container already below 10m is left alone.
- Once a recommendation exists, changes under 10% (or 5m CPU and 1Mi memory) do
  not replace it, so normal drift in P95 usage does not reopen pull requests.
- A recommendation is deleted, and its open PR closed, when the workload's usage
  recovers or the workload is deleted, ignored, or scaled to zero. Missing data
  and failed queries never withdraw a recommendation.

See [attribution.md](attribution.md) for the cost model and
[architecture.md](architecture.md) for the reconcile loop.
