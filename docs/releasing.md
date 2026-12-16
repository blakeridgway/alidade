# Releasing

Releases are manual signed SemVer tags while the project is pre-1.0.

## Versioning

`v0.x.y` until the API stabilizes. Until `1.0`, breaking changes bump the minor
version. Draft themes:

- `v0.1` — cost wiring, recommendations, TTL, and idempotent Forgejo publishing
- `v0.2` — Helm values publishing and release automation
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

Pushing a `v*` tag runs `.github/workflows/release.yml`. The workflow builds
linux and darwin `amd64`/`arm64` CLI binaries with the Makefile's ldflags,
verifies the injected version metadata, and uploads the binaries plus
`SHA256SUMS` to the GitHub Release.

Build and publish container images and the Helm chart separately for now:

```sh
make build-images
helm package charts/alidade --destination dist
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

Add multi-arch image publication, Helm chart publishing, an SBOM, and cosign
signing to the release workflow.
