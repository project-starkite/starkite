#!/usr/bin/env bash
set -euo pipefail

CLUSTER_NAME="${KIND_CLUSTER_NAME:-starkite-k8s-e2e}"
KIND_NODE_IMAGE="${KIND_NODE_IMAGE:-kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
E2E_TMPDIR="$(mktemp -d)"

cleanup() {
  rm -rf "$E2E_TMPDIR"
  if [ "$KEEP_CLUSTER" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

for cmd in kind kubectl docker openssl base64; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "missing required tool: $cmd" >&2
    exit 1
  fi
done

echo "=== Recreating KinD cluster '$CLUSTER_NAME' ($KIND_NODE_IMAGE) ==="
kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
kind create cluster \
  --name "$CLUSTER_NAME" \
  --config tests/k8s-e2e/kind-config.yaml \
  --image "$KIND_NODE_IMAGE" \
  --wait 180s

echo "=== Pre-pulling busybox:1.36 inside KinD nodes ==="
for node in $(kind get nodes --name "$CLUSTER_NAME"); do
  docker exec "$node" crictl pull busybox:1.36
done

echo "=== Installing Metrics Server (insecure-tls for KinD) ==="
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/download/v0.7.2/components.yaml
kubectl -n kube-system patch deployment metrics-server --type='json' -p='[
  {"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"},
  {"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--metric-resolution=15s"}
]'
kubectl -n kube-system rollout status deployment/metrics-server --timeout=120s

echo "=== Waiting for Metrics Server node metrics ==="
metrics_ready=0
for _ in $(seq 1 30); do
  if kubectl top nodes >/dev/null 2>&1; then
    metrics_ready=1
    break
  fi
  sleep 3
done
if [ "$metrics_ready" != "1" ]; then
  echo "metrics-server did not start reporting node metrics within timeout" >&2
  kubectl -n kube-system get pods -l k8s-app=metrics-server
  exit 1
fi

echo "=== Generating local E2E fixtures ==="
printf 'port=8080\n' > "$E2E_TMPDIR/app.conf"
printf '\377\376\000\001' > "$E2E_TMPDIR/blob.bin"
printf '# comment line\nLOG_LEVEL=debug\nENV_NAME=e2e\n' > "$E2E_TMPDIR/app.env"
printf 'cp-roundtrip-payload-v0.13.1\n' > "$E2E_TMPDIR/cp-src.txt"

openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$E2E_TMPDIR/tls.key" \
  -out "$E2E_TMPDIR/tls.crt" \
  -days 1 \
  -subj "/CN=e2e.local" >/dev/null 2>&1

openssl req -new -newkey rsa:2048 -nodes \
  -keyout "$E2E_TMPDIR/csr.key" \
  -subj "/CN=starkite-e2e-user" 2>/dev/null | base64 | tr -d '\r\n' > "$E2E_TMPDIR/csr.b64"

if [ ! -x ./bin/kite ]; then
  echo "=== Building kite binary ==="
  make kite
fi

echo "=== Running Starkite Kubernetes live E2E suite ==="
E2E_TMPDIR="$E2E_TMPDIR" ./bin/kite run ./tests/k8s-e2e/e2e_test.star --sandbox-enabled=false --env-inherit
