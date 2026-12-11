# Contributing to Alidade

Thanks for contributing. Alidade uses trunk-based development, small pull
requests, signed commits, and a Developer Certificate of Origin (DCO).

By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

## Reporting security issues

Do not open a public issue. See [SECURITY.md](SECURITY.md) for private
reporting.

## Before you start

- Open an issue for non-trivial changes: new features, CRD or CLI changes,
  behavior changes, or anything security-sensitive.
- Small fixes, docs, and tests can go straight to a pull request.
- Check the status table in the [README](README.md) so you know what is already
  implemented versus planned.

## Governance and roadmap

- [GOVERNANCE.md](GOVERNANCE.md) covers roles and decision-making.
- [ROADMAP.md](ROADMAP.md) lists priorities and good first issues.
- [SUPPORT.md](SUPPORT.md) explains where to ask questions.
- [docs/compatibility.md](docs/compatibility.md) covers deprecation and API
  stability.

## Development setup

To run the local checks (`make all`), you need:

- Go 1.26.12+ (the version declared in `go.mod`)
- Rust stable with the `rustfmt` and `clippy` components
- Helm 3.x (CI pins 3.22.1)
- a C toolchain for `go test -race`

To run the operator against a cluster, you also need:

- `kubectl`
- a cluster with Prometheus
- optional: kind or minikube for local testing

Clone the repository (or your fork, then add upstream):

```sh
git clone git@github.com:blakeridgway/alidade.git
cd alidade
make all
```

If you are working from a fork:

```sh
git clone git@github.com:<you>/alidade.git
cd alidade
git remote add upstream git@github.com:blakeridgway/alidade.git
```

The repository uses the SHA-256 object format. `git clone` negotiates it
automatically; do not `git init` a SHA-1 repository and push to it.

## DCO and commit signing

Every commit in a pull request must carry a DCO sign-off:

```sh
git commit -s -m "feat(operator): add a thing"
```

The `-s` flag appends the required `Signed-off-by` trailer. The DCO check only
examines commits in a pull request, so existing history is not retroactively
judged. Web-based edits can get the sign-off automatically when the repository
requires web sign-off.

Commit signing is **encouraged, not required** for contributors. Maintainers
sign their commits and release tags; see [docs/signing.md](docs/signing.md). You
do not need a YubiKey to contribute.

## Branches

`main` is protected. Use a short-lived branch from `main`:

```text
feat/<slug>
fix/<slug>
docs/<slug>
chore/<slug>
test/<slug>
ci/<slug>
```

Rebase on `main` before review. Branches are deleted after merge.

## Pull requests

1. Branch from `main`.
2. Keep the change focused; aim for under ~400 changed lines. Split larger work.
3. Add or update tests for behavior changes.
4. Update docs for user-facing changes.
5. Run `make all` locally.
6. Open a PR using the template. The title must be a Conventional Commit.
7. Wait for CI and review. Resolve every conversation.
8. Merge with **Squash and merge**; the PR title becomes the commit subject.

### PR titles

```text
type(scope): lowercase summary
```

Allowed types: `feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`,
`perf`, `build`. Scope is optional, for example `feat(operator): ...`.

### Review

- One approval for normal changes.
- Two approvals for changes under `api/`, `config/rbac/`,
  `.github/workflows/`, or anything security-sensitive.
- CODEOWNERS applies. While the project has a single maintainer, the maintainer
  may use admin bypass to merge their own PRs; the intent is a normal review
  process as soon as a second maintainer joins.

### Labels

Maintainers use `area/*`, `kind/*`, `good first issue`, `help wanted`, and
`needs-triage`. You do not need to label your own PR.

## What reviewers look for

- Correctness, and tests that would catch a regression.
- Backward compatibility of CRDs, CLI flags, annotations, and config.
- Least-privilege RBAC; the TTL reaper is the only identity with namespace
  delete rights.
- No secrets, credentials, or generated artifacts.
- Money math stays in `decimal`, never `float64`.
- Docs for anything a user can observe.

## Code style

- Go: `gofmt`, `go vet`; keep packages small and focused.
- Rust: `cargo fmt`, `cargo clippy --all-targets -- -D warnings`.
- Helm: `helm lint` and `helm template`.
- Avoid new dependencies unless they earn their place.
- Keep generated files (CRDs, deepcopy, lockfiles) in sync.

### Editor settings

The repository ships an `.editorconfig` for consistent whitespace:

- Go and `go.mod`: tabs (displayed as four columns)
- Rust: four spaces
- YAML, JSON, Markdown, shell: two spaces
- Makefile: tabs
- UTF-8, LF line endings, and a final newline
- Markdown preserves trailing whitespace because two spaces are a hard line break

Most editors support EditorConfig natively or with a plugin. `gofmt`, `cargo
fmt`, and `helm lint` remain the source of truth for formatting.

## Testing

- Go logic gets unit tests. Controller behavior should gain envtest coverage as
  it lands.
- Rust parsing and normalization are tested with fixtures under
  `ingest/src` and `testdata/`.
- `make all` runs the same checks as CI: formatting, vet, build, Go tests,
  Rust fmt/clippy/tests, and Helm lint.
- `make e2e` runs the kind + Prometheus smoke test. It needs Docker, takes
  roughly 10–15 minutes, and deletes its own cluster. See
  [docs/e2e.md](docs/e2e.md).
- `make audit` runs govulncheck and cargo audit; see
  [docs/audits.md](docs/audits.md).

CI additionally runs Trivy and Gitleaks via the `Security` workflow,
govulncheck and cargo audit, plus the DCO and PR-title checks. See
[docs/audits.md](docs/audits.md) for triage.

## Releases

Releases are manual signed SemVer tags while the project is pre-1.0. See
[docs/releasing.md](docs/releasing.md).

## License

Alidade is licensed under Apache-2.0. By contributing you agree that your
contribution is licensed under the same terms and certify it with the DCO.
