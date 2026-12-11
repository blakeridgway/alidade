# Alidade

**Take an accurate bearing on Kubernetes cost and capacity.**

Alidade is a GitOps-native cost and capacity operator for Kubernetes. A Go
control plane compares what workloads *request* against what they actually
*use* (via Prometheus), and a Rust ingest service turns Azure Cost Management
exports into cluster spend allocated back to namespaces. Rather than patching
live objects, Alidade proposes changes through pull requests against the
repository that owns the manifests.

> **Status: early development.** The reconcile loop, recommendation CRDs, CLI
> reporting, cost attribution, Rust CSV/gzip ingest, TTL reaper, Forgejo
> publisher, Helm chart, and security CI are in place. Parquet/gRPC ingest and
> multi-cluster support are not. See [Status](#status) and the
> [Roadmap](ROADMAP.md).

## Why

In a GitOps shop, any tool that mutates running workloads is fighting the
reconciler. Alidade computes and proposes through pull requests, and only acts
directly on things Git does not own (annotated ephemeral namespaces).

## Status

| Area | State |
|---|---|
| `CostPolicy` / `RightsizingRecommendation` CRDs | ✅ implemented |
| PromQL P95 usage vs. requests; recommendations | ✅ implemented |
| `alidade report`, `alidade cost`, `alidade ttl list/set/extend` | ✅ implemented |
| Decimal cost attribution and monthly savings | ✅ implemented |
| Azure CSV/gzip ingest (`/costs`, `/metrics`, `/healthz`) | ✅ implemented |
| CRDs, RBAC, Helm chart, hardening, security CI | ✅ implemented |
| Forgejo pull-request publisher | ✅ implemented (idempotent, dry-run default) |
| TTL reaper worker | ✅ implemented (opt-in, dry-run by default) |
| Parquet, gRPC, multi-cluster, UI | 🚧 planned |

## Quickstart

- **Try it locally:** [kind + Prometheus quickstart](docs/quickstart-kind.md) —
  from a clean cluster to a `RightsizingRecommendation`.
- **Work on the code:** [CONTRIBUTING.md](CONTRIBUTING.md) has prerequisites,
  local checks, and the pull-request workflow.

```sh
make all          # format, lint, build, Go/Rust tests, Helm lint
make e2e          # full kind + Prometheus smoke test
make audit        # govulncheck + cargo audit
```

## Architecture

Alidade is a Go operator and CLI plus a Rust ingest worker. The operator watches
workloads, queries Prometheus, and writes recommendations; the ingest service
normalizes billing exports and serves cost records. TTL expiry is designed to
run under a separate least-privilege identity.

See [docs/architecture.md](docs/architecture.md) for the data flow, component
boundaries, design decisions, and repository layout.

## Documentation

| Guide | Contents |
|---|---|
| [Quickstart: kind + Prometheus](docs/quickstart-kind.md) | Clean-cluster install and first recommendation |
| [Architecture](docs/architecture.md) | Data flow, components, layout, design decisions |
| [Manifest location](docs/manifest-location.md) | How the PR publisher finds the file that owns a workload |
| [Configuration](docs/configuration.md) | `CostPolicy` fields, defaults, and examples |
| [Helm and CRDs](docs/helm.md) | Chart installation, CRD upgrades, and sync checks |
| [Cost attribution](docs/attribution.md) | Azure export → namespace allocation |
| [End-to-end test](docs/e2e.md) | Automated kind + Prometheus test |
| [Dependency audits](docs/audits.md) | govulncheck and cargo audit triage |
| [Compatibility](docs/compatibility.md) | v0.x deprecation and CRD versioning |
| [Commit signing](docs/signing.md) | YubiKey / SSH signing |
| [Branch protection](docs/branch-protection.md) | Required checks and merge policy |
| [Releasing](docs/releasing.md) | Signed tags and release steps |
| [Roadmap](ROADMAP.md) | v0.1 → v1.0 direction |
| [Changelog](CHANGELOG.md) | Notable changes |

## Community

- [Contributing](CONTRIBUTING.md)
- [Governance](GOVERNANCE.md)
- [Support](SUPPORT.md)
- [Security policy](SECURITY.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)

Report security issues through [SECURITY.md](SECURITY.md), not public issues.

## License

Apache License 2.0. See [LICENSE](LICENSE).
