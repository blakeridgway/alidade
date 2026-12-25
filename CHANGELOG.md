# Changelog

All notable changes to Alidade are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- Cost attribution wired through the operator and CLI: `alidade cost`, monthly
  allocation by namespace, and `EstimatedMonthlySavings` on recommendations.
- The operator ignores system namespaces by default, with extra ignores
  configurable through `CostPolicy.spec.ignoreNamespaces`.
- Kind-based end-to-end smoke test that installs kube-prometheus-stack and
  Alidade, deploys an over-requested workload, and asserts a rightsizing
  recommendation.
- Gzipped Azure export fixture test covering normalized rows and AKS filtering
  in the Rust ingest.
- `alidade version` reports the version, commit, and build date injected with
  Makefile `-ldflags`. The tag-driven release workflow builds CLI and ingest
  binaries, pushes multi-arch operator/ingest/TTL images, packages the Helm
  chart with `SHA256SUMS`, and drafts a GitHub Release; it also supports a
  manual dry-run dispatch.
- Quickstart guide for kind and kube-prometheus-stack that ends in a
  `RightsizingRecommendation`.
- `.editorconfig` for consistent whitespace and line endings across Go, Rust,
  YAML, Markdown, and repository tooling.
- Opt-in TTL reaper worker with dry-run, warning and reaped events, unit tests,
  and Helm templates under a separate least-privilege ServiceAccount.
- `alidade ttl extend` and `alidade ttl set` update the namespace expiry
  annotation and print the resulting timestamp.
- Forgejo publisher that renders a patched Deployment from a
  RightsizingRecommendation, creates a branch, commits the manifest, and opens
  a pull request. The token is read from a Secret and dry-run is the default.
- The Helm chart now ships both CRDs under `charts/alidade/crds`, so
  `helm install` creates them. Helm does not upgrade `crds/`; `docs/helm.md`
  documents the `make install-crds` upgrade path and the sync check.
- Idempotent Forgejo publishing: content hashes in branch names and PR bodies,
  equivalent open PR reuse, stale-PR closure, satisfied-recommendation and
  missing-target cleanup, and finalizer-based cleanup when a recommendation is
  deleted.
- Design for manifest discovery in the Forgejo publisher, covering the
  `alidade.ridgwaysystems.org/manifest-path` annotation, repository search,
  multi-document YAML, Kustomize overlays, and Helm-managed workloads.
- CI runs govulncheck and cargo audit on pull requests and `main`; triage
  guidance is in `docs/audits.md`.
- Trivy and Gitleaks security workflow with SARIF upload.
- Contributing guide, code of conduct, security policy, issue and PR templates,
  CODEOWNERS, Dependabot, and branch-protection tooling.
- Open-source governance, roadmap, support policy, compatibility policy, and
  label taxonomy.

### Changed

- CRD groups, annotations, and labels now use `alidade.ridgwaysystems.org`.
- Commit signing is encouraged for contributors and required for releases; DCO
  sign-off is required for pull-request commits.
- Go module now requires Go 1.27.5, `golang.org/x/net` is v0.64.0, and
  Kubernetes dependencies are v0.38.0 with controller-runtime pinned to the
  k8s 0.38-compatible commit. Go 1.27.5 and x/net address GO-2026-7037,
  GO-2026-7039, GO-2026-7049, GO-2026-7051, GO-2026-7052, and the other
  standard-library advisories reported by govulncheck. Container builds pin
  `golang:1.27.5`.
- Ingest container builds pin `rust:1.100-bookworm` and use `Cargo.lock` with
  `--locked`.
- Containers run as non-root with read-only root filesystems, dropped
  capabilities, and a `RuntimeDefault` seccomp profile.

### Fixed

- `alidade report` now surfaces `SAVINGS/MO`.
- Updated `serde_json` to 1.0.157 for RUSTSEC-2026-0649 and RUSTSEC-2026-0650.
