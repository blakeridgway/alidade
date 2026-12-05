# Governance

Alidade is a small, maintainer-led open-source project. This document describes
who can do what and how decisions are made. It is intentionally lightweight and
will evolve as the project grows.

## Roles

| Role | Who | Can |
|---|---|---|
| Contributor | anyone | Open issues, submit PRs, review and discuss |
| Reviewer | nominated by maintainers | Approve PRs, triage issues; no merge or release rights |
| Maintainer | project owner and trusted reviewers | Merge, release, manage security, change governance |

Maintainers are listed in `.github/CODEOWNERS` and on the repository’s people
page.

## Decision making

- **Lazy consensus.** Routine issues and PRs proceed when no maintainer objects
  within a reasonable review window.
- **Maintainer decision.** If consensus is not reached, a maintainer decides and
  explains the reasoning on the issue or PR.
- **Sensitive changes.** API/CRD changes, RBAC, security behavior, licensing,
  and governance changes need explicit maintainer approval. When two or more
  maintainers are active, aim for two approvals.
- **Security.** Vulnerabilities follow [SECURITY.md](SECURITY.md); do not debate
  exploit details in public issues.

## Becoming a maintainer

A contributor may be nominated after sustained, high-quality participation:
roughly five or more meaningful merged PRs over at least three months, sound
judgment in review, adherence to the [Code of Conduct](CODE_OF_CONDUCT.md), and
comfort handling security-sensitive changes.

Existing maintainers approve nominations by lazy consensus. A maintainer who has
been inactive for six months may move to emeritus status and return later
without re-applying.

## Releases

Maintainers cut signed SemVer tags and publish release notes. One maintainer
acts as release manager for a given release. See
[docs/releasing.md](docs/releasing.md).

## Changes to governance

Open a PR against this file. Governance changes need explicit maintainer
approval and a comment period of at least seven days for non-trivial changes.

## License and contributions

Alidade is Apache-2.0. Contributions are accepted under the same license with a
DCO sign-off; there is no CLA.
