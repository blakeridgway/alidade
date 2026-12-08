# Branch protection

`main` is protected. Apply the settings with
`scripts/apply-branch-protection.sh` after `gh auth login`.

| Setting | Value |
|---|---|
| Require a pull request | yes |
| Required approvals | 1 |
| Dismiss stale approvals | yes |
| Require CODEOWNERS review | yes |
| Required checks | `build`, `test`, `rust`, `govulncheck`, `cargo-audit`, `helm`, `dco`, `pr-title`, `Trivy (vulns, misconfig, secrets)`, `Gitleaks (secret scan)` |
| Require branches up to date | yes |
| Require conversation resolution | yes |
| Require signed commits | **no** (encouraged; releases and maintainer commits are signed) |
| Require web commit sign-off | yes |
| Require linear history | yes |
| Force pushes / deletion | blocked |
| Squash merge | allowed |
| Merge commits / rebase merges | disabled |
| Auto-delete head branches | yes |
| GitHub Discussions | enabled |
| Admin bypass | allowed while solo |

## Signed commits

`required_signatures` is intentionally off. GitHub checks the commits on the PR
head branch before a squash merge, so requiring signatures would force every
contributor to set up signing, even though GitHub signs the final squash commit.
Maintainers still sign their own commits and release tags, and the DCO check
provides contribution provenance. If you later decide to require signatures, add
a contributor signing guide first.

## Solo maintainer exception

GitHub does not let you approve your own pull request, so a single maintainer
cannot satisfy the approval rule. While the project has one maintainer, admin
bypass is acceptable for your own PRs and `enforce_admins` stays `false`.

When a second maintainer joins:

1. Set `enforce_admins` to `true`.
2. Require at least one approval from someone other than the author.
3. Keep the two-approval convention for sensitive paths.

## Sensitive paths

Changes under these paths need two approvals by convention:

- `api/`
- `config/rbac/`
- `.github/workflows/`
- anything touching credentials, signing, or container security

GitHub branch protection cannot express a higher approval count per path; this
is enforced by CODEOWNERS and review discipline.

## Applying

```sh
gh auth login
./scripts/apply-branch-protection.sh blakeridgway/alidade
```

The script also enables Discussions and web commit sign-off, and configures
squash-only merging. Open one PR first so the check names exist in the
repository; otherwise the required-check list may look empty in the UI.
