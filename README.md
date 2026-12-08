# Alidade

**Take an accurate bearing on Kubernetes cost and capacity.**

Alidade is a GitOps-native cost and capacity operator for Kubernetes. A Go
control plane compares what workloads *request* against what they actually
*use* (via Prometheus), and a Rust ingest service turns Azure Cost Management
exports into cluster spend that is allocated back to namespaces. Rather than
patching live objects, Alidade is designed to propose changes through pull
requests against the repository that owns the manifests.

> **Status: early development.** The reconcile loop, recommendation CRDs, CLI
> reporting, attribution math, Rust CSV/gzip ingest, and Helm chart are in
> place. Forgejo PR generation, the TTL reaper worker, Parquet/gRPC ingest, and
> multi-cluster support are not yet implemented. See [Status](#status).

## Why

In a GitOps shop, any tool that mutates running workloads is fighting the
reconciler. Alidade computes and proposes through pull requests, and only acts
directly on things Git does not own (annotated ephemeral namespaces).

## Status

| Area | State |
|---|---|
| `CostPolicy` and `RightsizingRecommendation` CRDs | ✅ implemented |
| PromQL P95 usage vs. resource requests | ✅ implemented |
| `alidade report` and `alidade ttl list` | ✅ implemented |
| Decimal-safe cost attribution and `alidade cost` | ✅ implemented, tested |
| Monthly savings on recommendations | ✅ implemented |
| Azure CSV/gzip ingest (`/costs`, `/metrics`, `/healthz`) | ✅ implemented |
| CRDs, RBAC, Helm chart, Dockerfiles | ✅ implemented |
| Forgejo pull-request generation | 🚧 planned |
| TTL reaper worker | 🚧 logic and RBAC only |
| Parquet exports and gRPC codegen | 🚧 planned |
| Multi-cluster, forecasting, UI | 🚧 out of scope for v0 |

## Architecture

```
Azure Cost Export ──► alidade-ingest (Rust) ──/costs──┐
                                                       ▼
Prometheus ◄────── alidade-operator (Go) ──► RightsizingRecommendation
                                                       │
                                                       ▼
                                              Forgejo PR (planned)
                                                       │
                                              Argo CD / Flux ──► cluster
```

See [`docs/architecture.md`](docs/architecture.md) for component boundaries and
design decisions.

## Components

| Component | Language | Responsibility | State |
|---|---|---|---|
| `alidade-operator` | Go | CRDs, reconcile loop, PromQL queries, recommendations | core implemented |
| `alidade` (CLI) | Go | Reports and TTL inspection | implemented |
| `alidade-ingest` | Rust | Azure export ETL, normalization, cost series | CSV/gzip implemented |
| `alidade-ttl` | Go | Opt-in namespace expiry under separate RBAC | planned |

## Layout

```
api/v1alpha1/          CRD types and deepcopy
cmd/operator/          Controller manager
cmd/alidade/           CLI (cobra)
internal/controller/   CostPolicy reconciler
internal/promql/       Minimal Prometheus HTTP client
internal/attribution/  Proportional cost allocation
internal/ttl/          Namespace expiry logic
contracts/cost/v1/     Protobuf contract (source of truth)
ingest/                Rust Azure-export ETL service
config/                CRDs, RBAC, samples
charts/alidade/        Helm chart
docs/                  Architecture, attribution, signing
testdata/              Azure export fixtures
```

## Prerequisites

- Go 1.26.11+
- Rust stable (1.83+)
- Helm 3.x
- `kubectl`, plus a cluster with Prometheus for the operator
- Optional: kind or minikube for local testing
- For signed commits: Git 2.34+, OpenSSH 9+, and a FIDO2 YubiKey (see
  [`docs/signing.md`](docs/signing.md))

## Quickstart

```sh
make build        # go build ./...
make test         # go test ./...
make rust-check   # cargo check in ingest/
make helm-lint    # helm lint charts/alidade
make install-crds # kubectl apply -f config/crd/bases
```

Apply a sample policy:

```sh
kubectl apply -f config/samples/costpolicy.yaml
```

Run the operator against the current kubeconfig:

```sh
go run ./cmd/operator
```

Run the ingest service against the bundled fixture:

```sh
cd ingest
ALIDADE_EXPORT=../testdata/azure_export/sample.csv cargo run
# curl http://localhost:8090/costs
```

Print recommendations, cost allocation, and TTLs with the CLI:

```sh
go run ./cmd/alidade report
go run ./cmd/alidade cost --ingest http://localhost:8090
go run ./cmd/alidade ttl list
```

## Configuration

Alidade is configured through a cluster-scoped `CostPolicy`:

```yaml
apiVersion: alidade.example.com/v1alpha1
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

- `dryRun` defaults to true; recommendations are advisory.
- `cpuThresholdPercent` and `memoryThresholdPercent` define what counts as
  over-requested.
- `ignoreNamespaces` adds to the built-in ignore list (`kube-system`,
  `kube-public`, `kube-node-lease`, `alidade-system`).
- `gitops` describes the repository the PR publisher will target (planned).

## How it works

1. The operator lists Deployments, skips the built-in ignore list and any
   `ignoreNamespaces`, and computes requested CPU/memory from the pod template.
2. It queries Prometheus for P95 usage over `lookbackWindow`.
3. If usage falls below the configured threshold, it creates a
   `RightsizingRecommendation` with the current and proposed requests.
4. In the planned v0.1 loop, a recommendation becomes a pull request against
   the GitOps repository (Forgejo), keeping Argo CD / Flux authoritative.
5. `alidade-ingest` parses Azure Cost Management exports, normalizes them, and
   serves cost records. When `ingestEndpoint` is set, the operator fetches those
   records, derives a cost-per-core-month, and fills `EstimatedMonthlySavings`
   on each recommendation. `alidade cost` allocates cluster spend across
   namespaces by request-hours; the unallocated remainder is reported as
   `cluster-overhead`. See [`docs/attribution.md`](docs/attribution.md).
6. Namespaces annotated with `alidade.io/expires-at` are eligible for reaping
   by a separate, least-privilege worker.

## Development notes

- The GitHub repository uses the SHA-256 object format. `git clone` negotiates
  it automatically; do not `git init` and push to it from a SHA-1 repo.
- Commits are signed with a FIDO2 YubiKey. Setup lives in
  [`docs/signing.md`](docs/signing.md).
- `make all` runs the Go build, Rust check, tests, and Helm lint.
- `make e2e` runs the kind + Prometheus smoke test; see
  [`docs/e2e.md`](docs/e2e.md).
- `make audit` runs govulncheck and cargo audit; see
  [`docs/audits.md`](docs/audits.md).
- CI runs Trivy (vulnerabilities, misconfiguration, secrets) and Gitleaks on
  push, pull request, and a weekly schedule. Trivy findings are uploaded to the
  GitHub Security tab.

## Community

- [Contributing](CONTRIBUTING.md)
- [Governance](GOVERNANCE.md)
- [Roadmap](ROADMAP.md)
- [Support](SUPPORT.md)
- [Security policy](SECURITY.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)

## Contributing

See [`CONTRIBUTING.md`](CONTRIBUTING.md) for the development workflow, DCO,
review rules, and compatibility policy. Commit signing is encouraged but not
required for contributors; maintainers sign their commits and release tags.
Security issues go through [`SECURITY.md`](SECURITY.md), not public issues.

## License

Apache License 2.0. See [`LICENSE`](LICENSE).
