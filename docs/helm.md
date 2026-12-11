# Helm and CRDs

The Helm chart ships both Alidade CRDs under
[`charts/alidade/crds`](../charts/alidade/crds):

- `costpolicies.alidade.ridgwaysystems.org`
- `rightsizingrecommendations.alidade.ridgwaysystems.org`

The source of truth remains [`config/crd/bases`](../config/crd/bases).

## First install

`helm install` and `helm upgrade --install` create the CRDs on a cluster where
they do not exist yet:

```sh
helm upgrade --install alidade charts/alidade \
  --namespace alidade-system --create-namespace
```

To inspect the rendered CRDs without installing:

```sh
helm template alidade charts/alidade --include-crds
```

## Upgrades

Helm does not upgrade files in `crds/` during `helm upgrade`. This is a Helm
safety behavior: it avoids replacing a CRD schema while custom resources still
use it.

When a release changes a CRD schema, apply the updated CRDs before upgrading the
chart:

```sh
make install-crds
helm upgrade alidade charts/alidade --namespace alidade-system
```

Or apply them directly:

```sh
kubectl apply -f config/crd/bases
```

`make install-crds` still works as a standalone command and is the recommended
upgrade step when the CRD manifests change.

`helm uninstall` removes the release resources but leaves the CRDs and custom
resources in place. Delete them manually only when you intend to remove all
Alidade state.

## Keeping the copies in sync

`config/crd/bases` is canonical. After changing a CRD, run:

```sh
make sync-crds
```

`make check-crds` verifies that `charts/alidade/crds` matches
`config/crd/bases`. It also runs as part of `make helm-lint` and CI.
