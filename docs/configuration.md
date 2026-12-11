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
| `dryRun` | boolean | `true` | Reserved for the planned PR publisher; recommendations are always advisory |
| `ttlDefault` | duration string | — | Reserved; the reaper uses `alidade.ridgwaysystems.org/expires-at` |
| `gitops` | object | — | Target for the planned PR publisher |

The built-in ignore list is `kube-system`, `kube-public`, `kube-node-lease`, and
`alidade-system`. Entries in `ignoreNamespaces` are added to that list; they do
not replace it.

## GitOps target

`gitops` describes the repository that the planned Forgejo publisher will
target. It is not used yet.

| Field | Notes |
|---|---|
| `provider` | Currently `forgejo` |
| `url` | Base URL of the Forgejo instance |
| `repository` | `owner/name` of the GitOps repository |
| `branch` | Base branch for pull requests |
| `path` | Directory containing the manifests; also the fallback search root |
| `tokenSecret` | Secret containing the API token |
| `tokenSecretKey` | Key inside that Secret |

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
- `dryRun` is reserved for the planned PR publisher. There are no outbound
  writes today; recommendations are always advisory.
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
- The planned publisher locates a workload by its
  `alidade.ridgwaysystems.org/manifest-path` annotation first, then by
  searching `gitops.path` for exactly one identity
  match. Helm-managed workloads are advisory-only in v0.2. See
  [manifest-location.md](manifest-location.md).
- The operator treats missing Prometheus data as neutral: it uses the current
  request rather than recommending a cut.

See [attribution.md](attribution.md) for the cost model and
[architecture.md](architecture.md) for the reconcile loop.
