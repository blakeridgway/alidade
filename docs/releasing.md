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

7. Verify the tag locally:

   ```sh
   git tag -v v0.2.0
   ```

8. Build and attach artifacts manually for now:

   ```sh
   make build
   make build-images
   helm package charts/alidade --destination dist
   ```

9. Create the GitHub Release from the tag and paste the changelog section.

## Signing

`tag.gpgsign=true` and the SSH signing configuration are already set up; see
[docs/signing.md](signing.md). `git tag -s` uses the FIDO2 key, and `git tag -v`
verifies against `~/.config/git/allowed_signers`.

## Later

Once releases become frequent, add a tag-triggered workflow that builds
multi-arch binaries and images, publishes the Helm chart, emits an SBOM, and
signs artifacts with cosign.
