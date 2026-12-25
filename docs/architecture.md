# Architecture

Alidade has a Go control plane and a Rust data-plane worker. The split is
deliberate: Kubernetes and Git glue belong in Go, while high-volume billing
ingestion belongs in Rust.

## Data flow

See the [component diagram](#component-diagram) and [reconcile sequence diagram](#reconcile-and-cost-attribution-sequence) below for a visual overview.

```
Azure Cost Export ──► Blob Storage ──► alidade-ingest (Rust) ──/costs──┐
                                          │ /metrics                   │
                                          ▼                           ▼
                                   Prometheus ◄──── alidade-operator (Go)
                                                        │      │
                              PromQL (usage) ───────────┘      │ PR
                                   workload specs            ▼
                                                        Forgejo repo
                                                              │
                                                     Argo CD / Flux ──► cluster

alidade (CLI) ──► reads CRs + ingest ──► reports, diffs, TTL management
```

## How it works

1. The operator lists Deployments, skips the default ignore list and any
   `ignoreNamespaces`, and computes requested CPU/memory from the pod template.
2. It queries Prometheus for P95 usage over `lookbackWindow`.
3. If usage falls below the configured threshold, it creates a
   `RightsizingRecommendation` with the current and proposed requests. It
   withdraws the recommendation when it no longer applies.
4. The Forgejo publisher resolves the manifest that owns a workload, then
   turns a recommendation into a pull request against the GitOps repository,
   keeping Argo CD / Flux authoritative. See
   [manifest-location.md](manifest-location.md).
5. `alidade-ingest` parses Azure Cost Management exports, normalizes them, and
   serves cost records. When `ingestEndpoint` is set, the operator derives a
   cost-per-core-month and fills `EstimatedMonthlySavings`; `alidade cost`
   allocates spend by request-hours. See [attribution.md](attribution.md).
6. Namespaces annotated with
   `alidade.ridgwaysystems.org/expires-at` are reaped by the opt-in,
   least-privilege TTL worker.

## Diagrams

### Component diagram

```mermaid
flowchart LR
    Azure["Azure Cost Export / Blob Storage"] --> Ingest["alidade-ingest (Rust)"]
    Ingest -->|"/metrics"| Prom["Prometheus"]
    Ingest -->|"/costs"| Op["alidade-operator (Go)"]
    Ingest -->|"/costs"| CLI["alidade CLI (Go)"]
    Prom -->|"PromQL P95 usage"| Op
    K8s["Kubernetes API (Deployments, CostPolicy, RightsizingRecommendation)"] <-->|"list / reconcile"| Op
    K8s -->|"read CRs & annotations"| CLI
    Op -->|"PR"| Git["Forgejo GitOps Repo"]
    Git -.->|"sync"| Argo["Argo CD / Flux"]
    Argo -.->|"apply manifests"| Cluster["Kubernetes Cluster"]
    K8s -->|"alidade.ridgwaysystems.org/expires-at"| TTL["alidade-ttl reaper"]
```

### Reconcile and cost attribution sequence

```mermaid
sequenceDiagram
    participant Op as alidade-operator (Go)
    participant K8s as Kubernetes API
    participant Prom as Prometheus
    participant Ingest as alidade-ingest (Rust)
    participant CLI as alidade CLI

    Op->>K8s: Watch CostPolicy & list Deployments
    Op->>Prom: Query P95 CPU/memory over lookbackWindow
    Prom-->>Op: Usage series (empty treated as neutral)
    opt ingestEndpoint configured
        Op->>Ingest: GET /costs
        Ingest-->>Op: Normalized cost records (decimal strings)
    end
    alt usage below threshold
        Op->>K8s: Create or update RightsizingRecommendation
    end
    CLI->>K8s: Read RightsizingRecommendation & Namespace annotations
    CLI->>Ingest: GET /costs
    CLI-->>CLI: Compute request-hour attribution & savings report
```

## TTL reaper

The reaper is an opt-in, separate deployment with its own `ServiceAccount`. It
only considers namespaces annotated with
`alidade.ridgwaysystems.org/expires-at` (RFC3339):

- it emits a `ReapWarning` event when a namespace enters the warning window
  (default one hour before expiry);
- it emits a `Reaped` event at expiry and deletes the namespace;
- with dry-run enabled (the default), it emits the event and leaves the
  namespace in place.

Enable it with `ttlReaper.enabled=true`; set `ttlReaper.dryRun=false` to allow
deletion. The operator role does not have namespace delete rights. Override
`ttlReaper.image.repository` and `tag` when building the image locally with
`make build-images`.

## Responsibilities

| Component | Owns | Does not own |
|---|---|---|
| `alidade-operator` | CRDs, reconcile, PromQL, recommendations, Forgejo PRs | live workload mutation |
| `alidade` CLI | reporting, TTL inspection and annotation updates | live workload mutation |
| `alidade-ingest` | Azure export parsing, normalization, cost series | Kubernetes access |
| `alidade-ttl` | namespace expiry | other deletes |

## Repository layout

```
api/v1alpha1/          CRD types and deepcopy
cmd/operator/          Controller manager
cmd/alidade/           CLI (cobra)
internal/controller/   CostPolicy, publisher, and TTL reconcilers
internal/forgejo/      Forgejo API client
internal/publisher/    Manifest resolution and PR rendering
internal/promql/       Prometheus HTTP client
internal/attribution/  Proportional cost allocation
internal/report/       Request weights and savings math
internal/costclient/   Ingest client
internal/ttl/          Namespace expiry logic
contracts/cost/v1/     Protobuf contract
ingest/                Rust Azure-export ETL service
config/                CRDs, RBAC, samples
charts/alidade/        Helm chart
scripts/               Repository tooling
test/e2e/              kind + Prometheus smoke test
docs/                  Guides and reference
testdata/              Azure export fixtures
```

## Design decisions

1. **GitOps-native remediation.** The operator never patches running
   workloads. Recommendations become pull requests against the repository that
   owns the manifests, so Argo CD / Flux stays authoritative.
2. **Advisory by default.** `spec.dryRun` defaults to true. Only namespaces
   carrying `alidade.ridgwaysystems.org/expires-at` are eligible for the
   reaper, which runs under a separate ServiceAccount with namespace `delete`
   rights.
3. **Proportional allocation.** Azure exports cost per Azure resource, not per
   namespace. Alidade allocates cluster cost by request-hours and reports the
   remainder as `cluster-overhead`. See [attribution.md](attribution.md).
4. **Missing data is neutral.** If Prometheus returns nothing, the reconciler
   treats usage as equal to the current request rather than recommending a
   cut.
5. **Single cluster in v0.** Multi-cluster fan-out is a v0.2 concern.
6. **Manifest location is explicit first.** The publisher prefers the
   workload's `alidade.ridgwaysystems.org/manifest-path` annotation, falls
   back to a repository search that must produce exactly one identity match,
   and fails closed on ambiguity. Multi-document files and Kustomize patches
   are edited in place; Helm-managed workloads are advisory-only in v0.2. See
   [manifest-location.md](manifest-location.md).
7. **Publishing is opt-in and dry-run by default.** The operator reads the
   Forgejo token from a Secret in its own namespace. `spec.dryRun` defaults to
   true; setting it to false is the only way to create branches, commits, or
   pull requests. Each rendered change carries a content hash in its branch
   name and PR body, so equivalent open PRs are reused and stale ones close.

## CRDs

- `CostPolicy` (cluster-scoped): Prometheus URL, thresholds, lookback,
  allocation strategy, GitOps target, TTL default.
- `RightsizingRecommendation` (namespaced): target workload, current and
  recommended requests, confidence, estimated savings, status.

TTL is an annotation (`alidade.ridgwaysystems.org/expires-at`) rather than a
CRD, to keep the surface area small.

The CRD group, annotations, and labels all use `alidade.ridgwaysystems.org`, so
the project exposes one identifier instead of a separate prefix per surface.

`config/crd/bases` is the canonical CRD source. The Helm chart ships a copy in
`charts/alidade/crds` so first installs create the CRDs automatically; Helm does
not upgrade `crds/`. See [helm.md](helm.md).

## Contract

`contracts/cost/v1/cost.proto` is the source of truth between the Rust ingest
service and the Go consumers. Costs are decimal strings, never floats, so
rounding never silently loses money. Code generation (`buf generate`) is a
v0.1 task; the Go operator and CLI consume the HTTP `/costs` endpoint today,
and `/metrics` is scraped for ingest health.

## Out of scope for v0

Multi-cluster, forecasting, a UI, a Terraform provider, and automated
rightsizing of live objects. The recommendation object is deliberately
reviewable.
