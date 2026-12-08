# Security Policy

## Supported versions

Alidade is pre-1.0. Security fixes land on `main` and in the latest `v0.x`
release. There are no long-term support branches yet.

## Reporting a vulnerability

**Do not open a public issue.**

Use GitHub's private vulnerability reporting:

https://github.com/blakeridgway/alidade/security/advisories/new

If you cannot use GitHub, email `blake@blakeridgway.com`.

Please include:

- the affected version, tag, or commit,
- the impact and a reproduction or proof of concept,
- any known mitigations or a suggested fix.

We aim to acknowledge within 3 business days and to triage within 7. Fix timing
depends on severity and exploitability.

## Scope

In scope:

- the operator, CLI, and Rust ingest service,
- the Helm chart, CRDs, and RBAC manifests,
- release artifacts and container images.

Out of scope:

- theoretical findings without a plausible exploit path,
- vulnerabilities in third-party dependencies with no reachable impact,
- test fixtures and intentional example credentials.

## Hardening in place

- CI runs Trivy (vulnerabilities, misconfiguration, secrets) and Gitleaks.
- CI runs govulncheck and cargo audit on every PR and push to `main`; see
  [docs/audits.md](docs/audits.md).
- RBAC is least privilege; the TTL reaper is the only identity with namespace
  delete rights.
- Commits and release tags are signed.
- Container images run as non-root with a read-only root filesystem.
