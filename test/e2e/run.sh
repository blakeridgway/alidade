#!/usr/bin/env bash
set -euo pipefail

# End-to-end smoke test for Alidade.
#
# Creates a dedicated kind cluster, installs kube-prometheus-stack and Alidade,
# deploys an over-requested sample workload, and asserts that the operator
# creates a RightsizingRecommendation. The kind cluster is always deleted.

CLUSTER_NAME="${CLUSTER_NAME:-alidade-e2e}"
OPERATOR_IMAGE="${OPERATOR_IMAGE:-alidade-operator:e2e}"
RELEASE="${RELEASE:-alidade}"
ALIDADE_NS="${ALIDADE_NS:-alidade-system}"
MONITORING_NS="${MONITORING_NS:-monitoring}"
APP_NS="${APP_NS:-e2e-apps}"
APP_NAME="${APP_NAME:-idle}"
PROM_PORT="${PROM_PORT:-19090}"
KIND_WAIT="${KIND_WAIT:-180s}"
METRIC_WAIT="${METRIC_WAIT:-600}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

# Never touch the caller's kubeconfig or current context.
KUBECONFIG_FILE="$(mktemp)"
export KUBECONFIG="$KUBECONFIG_FILE"

for cmd in docker kind kubectl helm jq curl; do
  command -v "$cmd" >/dev/null || {
    echo "missing required command: $cmd" >&2
    exit 1
  }
done

cleanup() {
  _status=$?
  set +e
  if [[ -n "${PORT_FORWARD_PID:-}" ]]; then
    kill "$PORT_FORWARD_PID" >/dev/null 2>&1
    wait "$PORT_FORWARD_PID" 2>/dev/null
  fi
  echo "==> deleting kind cluster $CLUSTER_NAME"
  kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1
  rm -f "$KUBECONFIG_FILE"
  exit "$_status"
}
trap cleanup EXIT

echo "==> e2e: cluster=$CLUSTER_NAME image=$OPERATOR_IMAGE"

# Start from a clean slate if a previous run left a cluster behind.
kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG_FILE" --wait "$KIND_WAIT"

echo "==> building operator image"
docker build -f Dockerfile.operator -t "$OPERATOR_IMAGE" .

echo "==> loading operator image into kind"
kind load docker-image "$OPERATOR_IMAGE" --name "$CLUSTER_NAME"

echo "==> installing kube-prometheus-stack"
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update >/dev/null
helm repo update >/dev/null
helm upgrade --install monitoring prometheus-community/kube-prometheus-stack \
  --namespace "$MONITORING_NS" --create-namespace \
  --set grafana.enabled=false \
  --set alertmanager.enabled=false \
  --set nodeExporter.enabled=false \
  --set kubeStateMetrics.enabled=false \
  --set prometheus.prometheusSpec.retention=1h \
  --wait --timeout 15m

kubectl -n "$MONITORING_NS" wait --for=condition=Ready pod \
  -l app.kubernetes.io/name=prometheus --timeout=10m

PROM_SVC="$(kubectl -n "$MONITORING_NS" get svc -l app.kubernetes.io/name=prometheus -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
if [[ -z "$PROM_SVC" ]]; then
  PROM_SVC="monitoring-kube-prometheus-prometheus"
fi
echo "==> prometheus service: $PROM_SVC"

echo "==> installing Alidade (CRDs included in the chart)"
helm upgrade --install "$RELEASE" charts/alidade \
  --namespace "$ALIDADE_NS" --create-namespace \
  --set image.repository="${OPERATOR_IMAGE%:*}" \
  --set image.tag="${OPERATOR_IMAGE##*:}" \
  --set image.pullPolicy=IfNotPresent \
  --set ingest.enabled=false \
  --wait --timeout 5m

kubectl get crd \
  costpolicies.alidade.ridgwaysystems.org \
  rightsizingrecommendations.alidade.ridgwaysystems.org >/dev/null

echo "==> deploying sample workload"
kubectl create namespace "$APP_NS" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$APP_NS" apply -f test/e2e/sample-app.yaml
kubectl -n "$APP_NS" rollout status deployment/"$APP_NAME" --timeout=3m

echo "==> waiting for cAdvisor metrics"
kubectl -n "$MONITORING_NS" port-forward "svc/$PROM_SVC" "$PROM_PORT:9090" \
  >/tmp/alidade-e2e-portforward.log 2>&1 &
PORT_FORWARD_PID=$!

reachable=false
for _ in $(seq 1 30); do
  if curl -fsS "http://127.0.0.1:${PROM_PORT}/-/ready" >/dev/null 2>&1; then
    reachable=true
    break
  fi
  sleep 2
done
if [[ "$reachable" != true ]]; then
  echo "prometheus did not become reachable" >&2
  cat /tmp/alidade-e2e-portforward.log >&2 || true
  exit 1
fi

# Same shape as the operator's query. Subquery steps are aligned to 5 minutes, so
# this can stay empty for a few minutes after the inner rate has data, and the
# operator makes no recommendation without data.
metric_query="quantile_over_time(0.95, sum(rate(container_cpu_usage_seconds_total{namespace=\"${APP_NS}\",pod=~\"${APP_NAME}-.*\",container!=\"\"}[5m]))[10m:5m])"
deadline=$((SECONDS + METRIC_WAIT))
metrics_ready=false
while ((SECONDS < deadline)); do
  response="$(curl -fsS --get --data-urlencode "query=${metric_query}" \
    "http://127.0.0.1:${PROM_PORT}/api/v1/query" || true)"
  if [[ -n "$response" ]] && jq -e '.data.result | length > 0' >/dev/null 2>&1 <<<"$response"; then
    metrics_ready=true
    break
  fi
  sleep 5
done
if [[ "$metrics_ready" != true ]]; then
  echo "timed out waiting for cAdvisor metrics" >&2
  exit 1
fi

echo "==> creating CostPolicy"
found=false
for attempt in 1 2 3; do
  kubectl delete costpolicy e2e --ignore-not-found >/dev/null 2>&1 || true
  sed "s|__PROMETHEUS_URL__|http://${PROM_SVC}.${MONITORING_NS}.svc:9090|" \
    test/e2e/costpolicy.yaml | kubectl apply -f -
  found=false
  for _ in $(seq 1 30); do
    if kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" >/dev/null 2>&1; then
      found=true
      break
    fi
    sleep 2
  done
  [[ "$found" == true ]] && break
  echo "==> no recommendation yet (attempt $attempt), retrying"
done

if [[ "$found" != true ]]; then
  echo "timed out waiting for RightsizingRecommendation" >&2
  kubectl -n "$ALIDADE_NS" logs deployment/"${RELEASE}-operator" --tail=100 || true
  kubectl get costpolicy e2e -o yaml || true
  kubectl -n "$APP_NS" get deployments,rightsizingrecommendations -o wide || true
  exit 1
fi

current="$(kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" -o jsonpath='{.spec.current.cpuMilli}')"
recommended="$(kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" -o jsonpath='{.spec.recommended.cpuMilli}')"
if [[ -z "$current" || -z "$recommended" ]]; then
  echo "recommendation is missing CPU fields" >&2
  kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" -o yaml
  exit 1
fi
if ((recommended >= current)); then
  echo "expected recommended CPU ($recommended) < current CPU ($current)" >&2
  kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" -o yaml
  exit 1
fi

echo "==> success: recommended ${recommended}m < current ${current}m"
kubectl -n "$APP_NS" get rightsizingrecommendation "$APP_NAME" -o wide
