# Compatibility

Alidade is pre-1.0. The goal is to make breaking changes predictable and
documented, not to pretend the API is stable.

## Versioning

- Releases use SemVer tags: `v0.MINOR.PATCH`.
- Before `v1.0`, a breaking change bumps the minor version (`v0.2` → `v0.3`) and
  is called out in the changelog.
- Patch releases are bug and security fixes only.
- After `v1.0`, SemVer applies strictly.

## CRDs

- `v1alpha1` is the current storage version and may change before `v1beta1`.
- Adding optional fields is safe. Removing or renaming fields, changing units,
  or changing semantics is breaking.
- A new version (`v1beta1`, `v1`) requires a conversion webhook and a documented
  migration path before the old version is removed.
- Never reuse a field name or number with different semantics.
- The Helm chart installs its CRDs from `charts/alidade/crds` on first install.
  Helm does not upgrade files in `crds/`; run `make install-crds` before
  upgrading across a CRD schema change. See [helm.md](helm.md).

## CLI

- Flags may be added at any time.
- A flag or output format may be deprecated with a warning for at least one
  minor release before removal.
- Machine-readable output (`--output json`) is treated as API once it ships.

## Helm

- New values are additive.
- Renamed or removed values get a deprecation note in the chart changelog and a
  migration example.
- Default behavior changes are called out in release notes.

## Annotations and labels

`alidade.ridgwaysystems.org/expires-at` and `alidade.ridgwaysystems.org/owner`
are part of the user-facing contract. Changes follow the same deprecation
process.

## Deprecation process

1. Open an issue describing the change and the migration path.
2. Mark the old behavior deprecated and warn where practical.
3. Keep it for at least one minor release.
4. Remove it with a changelog entry and a minor (pre-1.0) or major (post-1.0)
   version bump.
