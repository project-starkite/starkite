# Controller Examples

These examples demonstrate building Kubernetes controllers with starkite's composable `k8s.controller()` API.

## Prerequisites

- A running Kubernetes cluster (e.g., `kind create cluster`)
- The `kite` binary (`make kite`), or the lean `kitecloud` edition (`make build-cloud`)

## Examples

### resource.star

Defines a `MyApp` CustomResourceDefinition using `k8s.obj.crd()`. This file is loaded by other scripts to share the CRD definition.

```bash
kite run resource.star
```

This prints the generated CRD YAML, useful for review or piping to `kubectl apply -f -`.

### deploy-controller.star

Deploys a complete controller stack programmatically: CRD, namespace, RBAC, and a controller Deployment. No YAML files needed — everything is expressed in Starlark.

```bash
# Deploy with defaults
kite run deploy-controller.star

# Override image and replicas
kite run deploy-controller.star --var image=myregistry/controller:v1.2.0 --var replicas=3
```

The script loads the CRD from `resource.star`, then creates all supporting resources (namespace, ServiceAccount, ClusterRole, ClusterRoleBinding) and the controller Deployment in sequence.

### Generating artifacts with `kite kube gen-controller-artifacts`

For teams that prefer static YAML, `kite` can generate manifests from a Starlark definition:

```bash
# Generate YAML manifests to stdout
kite kube gen-controller-artifacts \
    --controller controller.star \
    --resource resource.star \
    --image myregistry/myapp-controller:v1 \
    --namespace myapp-system > deploy.yaml

# Generate a Starlark deploy script
kite kube gen-controller-artifacts \
    --controller controller.star \
    --resource resource.star \
    --image myregistry/myapp-controller:v1 \
    --output script > deploy-controller.star

# Also generate a Dockerfile
kite kube gen-controller-artifacts \
    --controller controller.star \
    --image myregistry/myapp-controller:v1 \
    --dockerfile Dockerfile > deploy.yaml
```

**YAML output mode** (default) produces standard Kubernetes manifests suitable for `kubectl apply -f` or inclusion in Helm charts and kustomize bases.

**Script output mode** (`--output script`) produces a `.star` deployment script using `k8s.obj.*` constructors that you can customize further.

**Dockerfile** is generated only when `--dockerfile <name>` is provided (opt-in).

### configmap-sync.star

Watches ConfigMaps in a namespace and logs create/update/delete events.

```bash
kite run configmap-sync.star
kite run configmap-sync.star --var namespace=my-ns
```

Then in another terminal:
```bash
kubectl create configmap test --from-literal=key=value
kubectl delete configmap test
```

### deployment-scaler.star

Enforces a maximum replica count on deployments labeled `enforce-max-replicas=true`.

```bash
kite run deployment-scaler.star
kite run deployment-scaler.star --var max_replicas=5
```

Then in another terminal:
```bash
kubectl create deployment nginx --image=nginx --replicas=10
kubectl label deployment nginx enforce-max-replicas=true
# The controller will scale it down to 3 (or your configured max)
```

## How k8s.controller() works

Create a controller with `k8s.controller(...)`, register lifecycle hooks, and call `ctrl.run()` (which blocks like `http.server.serve()`, or use `ctrl.start()`/`ctrl.stop()`):

- **Automatic watch reconnection** with exponential backoff
- **Event deduplication** by resource namespace/name
- **Rate-limited retries** on handler errors via `ctrl.retry(...)`
- **Graceful shutdown** on `SIGTERM`/`SIGINT`

```python
ctrl = k8s.controller("resource-kind",
    namespace = "default",         # restrict to namespace
    labels = "app=myapp",          # label selector filter
    poll = "5m",                   # periodic re-reconcile interval
    workers = 1,                   # max concurrent handlers
)
ctrl.on_create(fn(obj))            # called on ADDED events
ctrl.on_update(fn(old, new))       # called on MODIFIED events
ctrl.on_delete(fn(obj))            # called on DELETED events
ctrl.on_reconcile(fn(obj))         # catch-all active-object handler
ctrl.run()
```
