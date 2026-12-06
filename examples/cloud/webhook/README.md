# Webhook Examples

Kubernetes admission webhook examples using `k8s.webhook()`.

## Prerequisites

- A running Kubernetes cluster (e.g., `kind create cluster`)
- TLS certificates (self-signed for testing, cert-manager for production)
- The `kite` binary (or the lean `kitecloud` edition)

## Examples

### validate-replicas.star

Rejects deployments with more than 10 replicas and requires a `team` label.

```bash
# Generate self-signed certs for testing
openssl req -x509 -newkey rsa:2048 -keyout /tmp/key.pem -out /tmp/cert.pem \
    -days 1 -nodes -subj '/CN=localhost'

# Run locally
kite run validate-replicas.star \
    --var tls_cert=/tmp/cert.pem \
    --var tls_key=/tmp/key.pem
```

### mutate-labels.star

Injects a `managed-by: starkite` label into all deployments.

```bash
kite run mutate-labels.star \
    --var tls_cert=/tmp/cert.pem \
    --var tls_key=/tmp/key.pem
```

## Generating deployment artifacts

```bash
# Generate YAML manifests
kite kube gen-webhook-artifacts \
    --webhook validate-replicas.star \
    --name replicas-webhook \
    --image myregistry/replicas-webhook:v1 \
    --namespace webhooks \
    --rule "group=apps resource=deployments operations=CREATE,UPDATE" > deploy.yaml

# Generate Starlark deployment script
kite kube gen-webhook-artifacts \
    --webhook validate-replicas.star \
    --name replicas-webhook \
    --image myregistry/replicas-webhook:v1 \
    --output script > deploy-webhook.star
```

## How k8s.webhook() works

`k8s.webhook()` creates a multi-route TLS HTTPS server that serves `AdmissionReview` endpoints alongside a built-in `GET /healthz` probe and automatically reloads rotated `tls_cert`/`tls_key` files without restarts. Call `wh.serve()` (blocking) or `wh.start()`/`wh.shutdown()`:

```python
wh = k8s.webhook(
    port = 9443,
    tls_cert = "/certs/tls.crt",
    tls_key = "/certs/tls.key",
)
wh.validate("/validate", validate_fn)  # fn(obj) -> bool or {"allowed": bool, "message": str}
wh.mutate("/mutate", mutate_fn)        # fn(obj) -> dict | AttrDict | None
wh.serve()
```

Objects are passed as AttrDicts with dot-access: `obj.metadata.name`, `obj.spec.replicas`.
