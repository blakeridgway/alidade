# Dependency audits

CI runs two advisory checks on every pull request and push to `main`:

- `govulncheck` for Go (`golang.org/x/vuln`)
- `cargo audit` for Rust (`rustsec/cargo-audit`)

Both fail the job when they report an actionable vulnerability.

## Run locally

```sh
make audit
```

Or individually:

```sh
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
(cd ingest && cargo audit)
```

Install the Rust tool once:

```sh
cargo install cargo-audit --version 0.23.0 --locked
```

`govulncheck` uses the active Go toolchain. CI installs the version declared in
`go.mod` (currently 1.26.12), which includes the standard-library fixes for
these advisories. If your local Go is newer but predates a fix (for example
1.27.4 before 1.27.5), run the scan with a patched toolchain:

```sh
GOTOOLCHAIN=go1.27.5 go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
```

## Triage: govulncheck

`govulncheck` reports vulnerabilities reachable from Alidade's code and prints
the module, fixed version, and call stack.

1. Read the advisory ID (`GO-...`) and the fixed version.
2. Upgrade the module:

   ```sh
   go get <module>@<fixed>
   go mod tidy
   make all
   ```

3. Re-run the check:

   ```sh
   go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
   ```

4. If no fix exists, document the exposure and a tracking issue in the PR. Do
   not blanket-ignore the finding.

Standard-library findings (for example, `net/http@go1.26`) are fixed by updating
the Go toolchain, not with `go get`. Raise the `go` directive and the CI Go
version together.

An advisory in an unused package may not appear; `govulncheck` reports reachable
vulnerabilities.

## Triage: cargo audit

`cargo audit` reports RUSTSEC advisories for the resolved `ingest/Cargo.lock`.

1. Read the advisory ID (`RUSTSEC-...`), crate, and patched versions.
2. Update the lockfile or manifest:

   ```sh
   cd ingest
   cargo update -p <crate>
   cargo test
   cargo clippy --all-targets -- -D warnings
   ```

3. Re-run:

   ```sh
   cargo audit
   ```

4. If there is no patched release, add a narrow, documented exception in
   `ingest/.cargo/audit.toml`:

   ```toml
   [advisories]
   ignore = ["RUSTSEC-2026-0000"] # reason, tracking issue
   ```

   Keep exceptions scoped and revisit them every release.

Warnings about yanked or unmaintained crates do not fail `cargo audit` by
default; review them and fix the lockfile when practical.

## Current pins

- Go 1.26.12 (CI reads `go.mod` via `actions/setup-go`)
- `govulncheck` v1.10.0
- `cargo-audit` 0.23.0
