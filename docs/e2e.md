# End-to-end test

`make e2e` (or `./test/e2e/run.sh`) is a full smoke test of the install path and
the reconcile loop.

## What it does

1. Creates a dedicated kind cluster.
2. Builds the operator image and loads it into kind.
3. Installs `kube-prometheus-stack` with Grafana, Alertmanager, node-exporter,
   and kube-state-metrics disabled.
4. Installs the Alidade Helm chart with the ingest service disabled; Helm
   installs the CRDs from `charts/alidade/crds`.
5. Deploys an over-requested `pause` workload (500m CPU request, near-zero
   usage).
6. Waits until Prometheus has cAdvisor metrics for that workload.
7. Creates a `CostPolicy` with a 10-minute lookback and the `monitoring`
   namespace ignored.
8. Waits for a `RightsizingRecommendation` and asserts that the recommended CPU
   is below the current request.
9. Deletes the kind cluster on exit, including on failure.

## Prerequisites

- Docker
- kind
- kubectl
- Helm 3.x
- `jq` and `curl`
- Network access to pull images and the Helm chart

## Run

```sh
make e2e
```

Runtime is roughly 10–15 minutes. The script always deletes the `alidade-e2e`
kind cluster; override the name with `CLUSTER_NAME=...`.

## CI

`.github/workflows/e2e.yml` runs on:

- a weekly schedule (Mondays 07:00 UTC)
- pushes to `release/**` branches and `v*` tags
- pull requests that change the e2e harness, the Helm chart, or the operator
  Dockerfile
- manual dispatch

## Troubleshooting

- The script owns its kind cluster; do not point it at an existing cluster.
- On failure it prints operator logs and the CostPolicy/Recommendation state
  before exiting.
- Port-forward logs are written to `/tmp/alidade-e2e-portforward.log`.
- Prometheus is installed as release `monitoring`; the service is discovered by
  the `app.kubernetes.io/name=prometheus` label.
- cAdvisor scraping comes from `kube-prometheus-stack`'s
  `kubelet.serviceMonitor.cAdvisor`, which is enabled by default.
