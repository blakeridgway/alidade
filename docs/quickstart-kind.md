# Quickstart: kind + Prometheus

This guide takes you from a clean machine to a `RightsizingRecommendation` using
a local [kind](https://kind.sigs.k8s.io/) cluster, Prometheus, and an
intentionally over-requested workload.

It takes about 15 minutes, most of which is waiting for Prometheus to collect
enough cAdvisor data. Everything runs locally, and the last step deletes the
cluster.

Run the commands from the root of the Alidade repository.

## Prerequisites

- Docker, running
- [kind](https://kind.sigs.k8s.io/docs/user/quick-start/#installation)
- `kubectl`
- Helm 3.x
- `jq` (optional, for readable metric output)
- Network access to pull images and the Helm chart

Check what you have:

```sh
docker version --format '{{.Server.Version}}'
kind version
kubectl version --client
helm version --short
```

## 1. Create a kind cluster

```sh
kind create cluster --name alidade-quickstart --wait 120s
kubectl config use-context kind-alidade-quickstart
kubectl get nodes
```

Expected (the Kubernetes version depends on your kind release):

```text
NAME                                     STATUS   ROLES           AGE   VERSION
alidade-quickstart-control-plane         Ready    control-plane   45s   v1.37.0
```

## 2. Install Prometheus

`kube-prometheus-stack` is the simplest way to get a Prometheus that already
scrapes the kubelet and cAdvisor. Disable Grafana, Alertmanager, node-exporter,
and kube-state-metrics to keep the local install small.

```sh
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update
helm repo update

helm upgrade --install monitoring prometheus-community/kube-prometheus-stack \
  --namespace monitoring --create-namespace \
  --set grafana.enabled=false \
  --set alertmanager.enabled=false \
  --set nodeExporter.enabled=false \
  --set kubeStateMetrics.enabled=false \
  --wait --timeout 15m
```

Wait for the Prometheus pod:

```sh
kubectl -n monitoring wait --for=condition=Ready pod \
  -l app.kubernetes.io/name=prometheus --timeout=10m
```

Expected:

```text
pod/prometheus-monitoring-kube-prometheus-prometheus-0 condition met
```

Confirm the service name used later by the operator:

```sh
kubectl -n monitoring get svc monitoring-kube-prometheus-prometheus
```

Expected (the cluster IP and age will differ):

```text
NAME                                      TYPE        CLUSTER-IP     EXTERNAL-IP   PORT(S)    AGE
monitoring-kube-prometheus-prometheus     ClusterIP   10.x.x.x       <none>        9090/TCP   2m
```

If that service does not exist, find the real one and substitute it in step 6:

```sh
kubectl -n monitoring get svc -l app.kubernetes.io/name=prometheus
```

## 3. Install Alidade

Build the operator image, load it into kind, and install the chart. Helm
installs the CRDs on this first install. The ingest service is disabled because
cost ingestion needs Azure exports; recommendations work without it.

```sh
docker build -f Dockerfile.operator -t alidade-operator:quickstart .
kind load docker-image alidade-operator:quickstart --name alidade-quickstart

helm upgrade --install alidade charts/alidade \
  --namespace alidade-system --create-namespace \
  --set image.repository=alidade-operator \
  --set image.tag=quickstart \
  --set image.pullPolicy=IfNotPresent \
  --set ingest.enabled=false \
  --wait --timeout 5m

kubectl -n alidade-system rollout status deployment/alidade-operator --timeout=2m
```

> On upgrades, Helm does not update the CRDs in `charts/alidade/crds`. Run
> `make install-crds` first when the CRD manifests change. See
> [Helm and CRDs](helm.md).

Expected:

```text
deployment "alidade-operator" successfully rolled out
```

## 4. Deploy an over-requested workload

The container asks for 500m CPU but, because it is the `pause` image, uses
almost none.

```sh
kubectl create namespace demo

kubectl -n demo apply -f - <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: idle
spec:
  replicas: 1
  selector:
    matchLabels:
      app: idle
  template:
    metadata:
      labels:
        app: idle
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: idle
          image: registry.k8s.io/pause:3.9
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
          resources:
            requests:
              cpu: 500m
              memory: 128Mi
EOF

kubectl -n demo rollout status deployment/idle --timeout=3m
```

Expected:

```text
deployment "idle" successfully rolled out
```

## 5. Wait for cAdvisor metrics

The operator takes P95 usage over `lookbackWindow` in 5-minute steps, so it
needs roughly five minutes of samples. It makes no recommendation without data.

In one terminal, port-forward Prometheus:

```sh
kubectl -n monitoring port-forward svc/monitoring-kube-prometheus-prometheus 9090:9090
```

In another terminal, poll for the workload:

```sh
curl -sG 'http://localhost:9090/api/v1/query' \
  --data-urlencode 'query=quantile_over_time(0.95, sum(rate(container_cpu_usage_seconds_total{namespace="demo",pod=~"idle-.*",container!=""}[5m]))[10m:5m])' \
  | jq .
```

Before the data is available, the result is empty:

```json
{
  "status": "success",
  "data": {
    "resultType": "vector",
    "result": []
  }
}
```

After five to ten minutes it returns the container's CPU usage in cores, which
is close to zero (your value will differ):

```json
{
  "status": "success",
  "data": {
    "resultType": "vector",
    "result": [
      {
        "metric": {},
        "value": [1700000000, "0.00002"]
      }
    ]
  }
}
```

Once `result` is not empty, stop the port-forward with `Ctrl-C` and continue. The
operator talks to the in-cluster service, not this port-forward.

## 6. Apply a CostPolicy

```sh
kubectl apply -f - <<'EOF'
apiVersion: alidade.ridgwaysystems.org/v1alpha1
kind: CostPolicy
metadata:
  name: quickstart
spec:
  prometheusURL: http://monitoring-kube-prometheus-prometheus.monitoring.svc:9090
  lookbackWindow: 10m
  cpuThresholdPercent: 50
  memoryThresholdPercent: 50
  ignoreNamespaces:
    - monitoring
  dryRun: true
EOF
```

`ignoreNamespaces` keeps the monitoring stack out of the results; system
namespaces such as `kube-system` and `alidade-system` are ignored by default.
`dryRun: true` means no pull requests are opened.

Check the policy:

```sh
kubectl get costpolicy quickstart
```

Expected:

```text
NAME         PHASE        AGE
quickstart   Reconciled   12s
```

If the phase is `AwaitingPrometheus`, check the `prometheusURL` and the service
name from step 2.

## 7. Observe the recommendation

```sh
kubectl -n demo get rightsizingrecommendations
```

Expected:

```text
NAME   WORKLOAD   CURRENT CPU   RECOMMENDED CPU   PHASE
idle   idle       500           10
```

The `PHASE` column is empty because no GitOps target is configured.
`RECOMMENDED CPU` is `10`, the minimum, because the pause container uses
essentially no CPU. The memory recommendation will be a small value well below
128Mi.

Inspect the full object:

```sh
kubectl -n demo get rightsizingrecommendation idle -o yaml
```

Relevant fields:

```yaml
spec:
  target:
    kind: Deployment
    namespace: demo
    name: idle
  current:
    cpuMilli: 500
    memoryBytes: 134217728
  recommended:
    cpuMilli: 10
    memoryBytes: 1258291
  confidence: medium
  window: 600s
```

The exact recommended memory varies with the container's working set.

### No recommendation yet?

1. Confirm the metric query in step 5 returns a value.
2. Check the operator logs:

   ```sh
   kubectl -n alidade-system logs deployment/alidade-operator --tail=50
   ```

3. Re-trigger reconciliation by deleting and reapplying the policy:

   ```sh
   kubectl delete costpolicy quickstart
   # re-run the kubectl apply block from step 6
   ```

## 8. Clean up

```sh
kind delete cluster --name alidade-quickstart
```

This removes the cluster and everything in it. If the port-forward is still
running, stop it first.

## What this proves

- The Helm chart installs the operator with the expected RBAC.
- The operator lists the workload, queries Prometheus, and creates a
  `RightsizingRecommendation`.
- The recommendation proposes reducing a 500m request to 10m for an idle
  container.

Cost reporting and monthly savings need the ingest service and Azure exports;
this quickstart deliberately leaves those out. See
[`docs/attribution.md`](attribution.md) for the cost model and
[`docs/e2e.md`](e2e.md) for the automated version of this flow.

## Troubleshooting

| Symptom | Check |
|---|---|
| `kind create cluster` fails | Docker is running and the kind version is current |
| Prometheus pod not ready | `kubectl -n monitoring get pods`; the chart install can take a few minutes |
| `prometheusURL` connection refused | Use the service name from `kubectl -n monitoring get svc -l app.kubernetes.io/name=prometheus` |
| No recommendation | Wait for the step 5 query to return a value; then delete/reapply the CostPolicy |
| Operator image not found | `docker images` and `kind load docker-image ... --name alidade-quickstart` |
| CRD schema mismatch after upgrade | Run `make install-crds` before `helm upgrade`; Helm does not update `crds/` |
| Port 9090 already in use | Port-forward a different local port and update the `curl` URL |
