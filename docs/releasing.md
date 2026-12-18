# Releasing

Releases are manual signed SemVer tags while the project is pre-1.0.

## Versioning

`v0.x.y` until the API stabilizes. Until `1.0`, breaking changes bump the minor
version. Draft themes:

- `v0.1` — cost wiring, recommendations, TTL, idempotent Forgejo publishing,
  and release automation
- `v0.2` — Helm values publishing
- `v0.3` — Azure Blob + Parquet ingest

## Release checklist

1. Confirm `main` is green: CI and Security workflows.
2. Update `CHANGELOG.md` under the new version.
3. Run the full local check:

   ```sh
   make all
   ```

4. Confirm the chart CRDs match the canonical manifests:

   ```sh
   make check-crds
   ```

5. Commit the changelog with a DCO sign-off:

   ```sh
   git commit -s -m "chore(release): v0.2.0"
   ```

6. Create a signed annotated tag:

   ```sh
   git tag -s v0.2.0 -m "v0.2.0"
   ```

7. Push the commit and tag:

   ```sh
   git push origin main --follow-tags
   ```

8. Verify the tag locally:

   ```sh
   git tag -v v0.2.0
   ```

9. Review the draft GitHub Release created by the workflow, verify the assets
   and checksums, then publish it.

Pushing a `v*` tag runs `.github/workflows/release.yml`. The workflow:

- runs the Go and Rust test suites and verifies `make check-version`;
- builds `alidade` for linux/darwin `amd64`/`arm64` with the Makefile ldflags;
- builds `alidade-ingest` for linux `amd64`/`arm64`;
- builds and pushes multi-arch images for `alidade-operator`,
  `alidade-ingest`, and `alidade-ttl` to GHCR tagged with the release tag;
- packages the Helm chart with the release tag as chart version and app version;
- generates `SHA256SUMS` and creates a **draft** GitHub Release with all assets.

Before a final release, test the workflow with a pre-release tag such as
`v0.1.0-rc.1`. A pre-release tag still creates a draft release and images tagged
with the pre-release tag. To validate without pushing images or creating a
release, run the Release workflow manually from Actions, enter the pre-release
tag, and leave `dry_run` enabled.

```sh
git tag -s v0.1.0-rc.1 -m "v0.1.0-rc.1"
git push origin v0.1.0-rc.1
```

## Version metadata

`alidade version` reports the version, commit, and build date:

```text
alidade v0.2.0 (commit 4a612cb..., built 2026-12-15T00:00:00Z)
```

The Makefile injects them with `-ldflags`:

```makefile
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS ?= -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
```

`make build` builds all Go packages plus `bin/alidade`. `make build-cli`
supports `GOOS`, `GOARCH`, and `CLI_OUT`, and `make check-version` asserts the
binary reports the expected metadata. Override `VERSION`, `COMMIT`, and `DATE`
to stamp an explicit build.

## Signing

`tag.gpgsign=true` and the SSH signing configuration are already set up; see
[docs/signing.md](signing.md). `git tag -s` uses the FIDO2 key, and `git tag -v`
verifies against `~/.config/git/allowed_signers`.

## Later

Add an SBOM and cosign signing to the release workflow.
