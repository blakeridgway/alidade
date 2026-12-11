# Roadmap

This is a direction, not a contract. Priorities can change based on user
feedback and security work. The current implementation status lives in the
[README](README.md#status).

## Guiding principles

- Advisory by default; propose changes through GitOps rather than mutating live
  workloads.
- Least-privilege by construction; destructive actions live behind a separate
  identity.
- Costs are decimals, never floats.
- Small, reviewable changes over big-bang rewrites.

## v0.1 — foundation (current)

- `CostPolicy` and `RightsizingRecommendation` CRDs.
- PromQL P95 usage vs. requests; recommendation creation.
- `alidade report`, `alidade cost`, and `alidade ttl list|set|extend`.
- Forgejo publisher: patch a recommendation's owning manifest and open a PR.
- Decimal cost attribution and monthly savings.
- Rust CSV/gzip Azure ingest with `/costs`, `/metrics`, `/healthz`.
- Helm chart, RBAC, container hardening, Trivy + Gitleaks.

## v0.2 — close the loop

- TTL reaper worker with events, dry-run, and a separate service account.
- Forgejo publisher: idempotent PRs, stale-PR cleanup, and values-based
  changes for Helm-managed workloads.
- envtest coverage for the reconciler.
- CRDs shipped in the Helm chart; `ServiceMonitor`.
- Release workflow for binaries, images, and the chart.

## v0.3 — real billing data

- Azure Blob Storage source and Parquet support.
- gRPC contract codegen from `contracts/cost/v1`.
- Direct attribution for managed disks and LoadBalancers.
- Cost trend and budget reporting.

## v0.4 — scale

- Multi-cluster inventory and allocation.
- Forecast and anomaly hints.
- Image signing and SBOMs (`cosign`, Syft).
- Optional UI or Grafana dashboards.

## v1.0 — stability

- Stable CRD/API surface with conversion webhooks.
- Upgrade and migration documentation.
- Two or more active maintainers.
- A documented security response history and release cadence.

## Good first issues

- Documentation fixes and examples.
- Additional Rust fixture tests for Azure export variants.
- Helm values documentation and linting.
- CLI output polish (`--output json|yaml`).
- Label and issue-template improvements.

Look for the `good first issue` and `help wanted` labels.

## Non-goals for v0.x

- Patching live workloads directly.
- Replacing Kubecost/OpenCost for full FinOps.
- A hosted SaaS control plane.
- A general-purpose UI.
