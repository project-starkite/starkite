---
title: "Kubernetes Controllers"
description: "Create background Kubernetes controllers and reconcile loops in Starlark"
weight: 18
---

# Kubernetes Controllers

A Kubernetes controller is an active reconciliation process that continually aligns the actual state of cluster resources with your declared configuration. Starkite implements this pattern through composable controller objects created via `k8s.controller()` (or `client.controller()`). You register lifecycle hooks, watches, filters, retries, or leader election on the controller object, then start it in the background with `ctrl.start()` or run it in blocking mode with `ctrl.run()`.

## How Reconcile Loops Work

Calling `ctrl.run()` blocks the script and runs the watch-based reconcile loop until interrupted (or use `ctrl.start()` / `ctrl.stop()` for non-blocking composition). The Starkite runtime manages the lower-level controller details, including:
* Reestablishing watch connections during network interruptions.
* Enforcing exponential backoff and rate-limiting for retries.
* Managing concurrent worker threads.
* Handling clean shutdowns on `SIGTERM` or `SIGINT`.

---

## Example: Pod Event Logger

This controller watches a resource and logs lifecycle events. The script registers edge-triggered hooks for pods in the `default` namespace:

```python
# pod-logger-controller.star
# Logs lifecycle events for all pods in the default namespace

def log_create(obj):
    print("ADDED | Pod Name:", obj.metadata.name, "| Status:", obj.status.phase)

def log_update(old, new):
    print("MODIFIED | Pod Name:", new.metadata.name, "| Status:", new.status.phase)

def log_delete(obj):
    print("DELETED | Pod Name:", obj.metadata.name)

print("Starting pod logger controller...")
ctrl = k8s.controller("pods", namespace = "default")
ctrl.on_create(log_create)
ctrl.on_update(log_update)
ctrl.on_delete(log_delete)
ctrl.run()
```

### Under the Hood
* **Registration**: Creating `ctrl = k8s.controller("pods", ...)` configures the target kind, and `ctrl.on_*()` attaches lifecycle handlers before starting.
* **The Callbacks**: Whenever a pod is created, updated, or deleted, Starkite invokes the matching lifecycle hook (`on_create(obj)`, `on_update(old, new)`, `on_delete(obj)`) or your active-object `on_reconcile(obj)` loop.
* **The Resource Object**: Each resource argument is passed as an `AttrDict`, allowing you to read nested fields using dot notation (e.g., `obj.status.phase`).

---

## Advanced Example: Enforcing Maximum Replicas

Controllers actively correct configuration drift. The following controller watches deployments labeled with `enforce-max-replicas=true`. If a deployment's replica count exceeds a configured maximum, the controller scales it back down via merge patch and emits a Kubernetes event. Built-in self-echo suppression ensures the controller's patch does not trigger a feedback loop.

```python
# max-replicas-controller.star
# Enforces a maximum replica limit on labeled deployments

max_replicas = var_int("max_replicas", 3)

def reconcile(deploy):
    name = deploy.metadata.name
    ns = deploy.metadata.namespace
    replicas = deploy.spec.get("replicas", 1)

    if replicas > max_replicas:
        print("[DRIFT DETECTED] %s/%s replicas=%d exceeds max=%d" % (ns, name, replicas, max_replicas))
        
        # Patch replicas to allowed maximum
        k8s.patch("deployment", name, {
            "spec": {"replicas": max_replicas}
        }, namespace=ns)

        # Emit an event attached to the deployment
        k8s.event(
            deploy,
            reason = "DriftCorrected",
            message = "Scaled down replicas from %d to %d" % (replicas, max_replicas),
            type = "Normal",
            namespace = ns,
        )
    else:
        print("[IN POLICY] %s/%s replicas=%d within limit (<= %d)" % (ns, name, replicas, max_replicas))

print("Starting max-replicas controller. Max allowed:", max_replicas)
ctrl = k8s.controller(
    "deployments",
    labels = "enforce-max-replicas=true",
    poll = "30s",
    health_port = 8081,
    workers = 2,
)
ctrl.on_reconcile(reconcile)
ctrl.run()
```

### Running the Controller Locally

Start the controller by passing the script to `kite run`:

```bash
# Start with default max_replicas=3
kite run ./max-replicas-controller.star --sandbox-net-allow --env KUBECONFIG

# Override variables at startup
kite run ./max-replicas-controller.star --sandbox-net-allow --env KUBECONFIG --var max_replicas=5
```

Test drift correction and health probes in another terminal:

```bash
# Create a deployment with 10 replicas and label it
kubectl create deployment alice-web --image=nginx:alpine --replicas=10
kubectl label deployment alice-web enforce-max-replicas=true

# Inspect the auto-corrected replica count and emitted event
kubectl get deployment alice-web
kubectl get events --field-selector involvedObject.name=alice-web

# Probe the embedded health server
curl -i http://localhost:8081/healthz
```

---

## Handler Registration

Attach one or more lifecycle hooks before calling `ctrl.run()` or `ctrl.start()`:

| Method | Callback Signature | Trigger Event / Lifecycle Role |
|:---|:---|:---|
| `ctrl.on_reconcile(fn)` | `fn(obj)` | Active-object reconciliation loop (fires only when `deletionTimestamp` is unset and event is not `DELETED`). Can return `None`, requeue duration string (e.g., `"10s"`), or `list[KubeResource]` of desired child resources |
| `ctrl.on_finalize(fn, name="")` | `fn(obj)` | Declarative teardown hook executed when `metadata.deletionTimestamp` is set before the finalizer is removed (defaults to `<resource>.<group>/finalizer` or `<resource>/finalizer`) |
| `ctrl.on_create(fn)` | `fn(obj)` | Edge-triggered hook on initial/created `ADDED` events |
| `ctrl.on_update(fn)` | `fn(old, new)` | Edge-triggered hook on `MODIFIED` events with cached prior snapshot |
| `ctrl.on_delete(fn)` | `fn(obj)` | Triggered on `DELETED` watch events |

---

## Configuration Options & Methods

Customize watch filtering and reconciliation behavior on `k8s.controller(...)`:

* **`namespace`**: Scope watch/reconcile to a namespace (or cluster-wide for cluster-scoped resources).
* **`labels`**: Filter watched resources using a label selector (e.g., `labels="app=web"`).
* **`field_selector`**: Filter watched resources using field expressions (e.g., `field_selector="metadata.name=web"`).
* **`poll`**: Duration string (e.g., `"30s"`) enabling periodic background reconciliation.
* **`workers`**: Integer count of concurrent workqueue workers (default `1`).
* **`health_port`**: Integer port number (e.g., `8081`) serving `/healthz` and `/readyz` probes.
* **`generation_changed`**: Boolean (default `True`). Suppresses `MODIFIED` events that do not change `.metadata.generation`.
* **`auto_status`**: Boolean (default `True`). Automatically manages `Ready=True` conditions and transition events unless the handler already called `k8s.status()` or `k8s.condition.set()`, or the condition already matches the current generation.

Additional optional controller methods:

* **`ctrl.watch(kind, map=None)`**: Watch owned children (`map=None`) or secondary unowned resources mapped via `map(obj) -> list[dict|str]` parent keys.
* **`ctrl.filter(fn)`**: Register a pre-enqueue predicate `fn(event, obj) -> bool`.
* **`ctrl.leader_election(id="", namespace="", identity="")`**: Enable distributed `coordination.k8s.io/v1` `Lease` locking; `/readyz` returns `200` on the leader and `503` on standby replicas.
* **`ctrl.retry(max_retries=5, backoff="5s")`**: Configure workqueue exponential retry backoff and retry cap.
* **`ctrl.start()` / `ctrl.stop()` / `ctrl.run()`**: Non-blocking start/stop or blocking execution until interrupted.

---

## Operator Pattern: Child Reconciliation & Finalizers

When writing Custom Resource Definition (CRD) operators, `reconcile(obj)` can return a list of desired child resources. The runtime automates child ownership, Server-Side Apply, and orphan pruning:

```python
def reconcile(site):
    name = site.metadata.name
    ns = site.metadata.namespace
    replicas = site.spec.get("replicas", 1)

    child_dep = k8s.obj.deployment(
        name = name,
        namespace = ns,
        replicas = replicas,
        containers = [k8s.obj.container(name="web", image="nginx:alpine")],
    )
    child_svc = k8s.obj.service(
        name = name,
        namespace = ns,
        ports = [k8s.obj.service_port(port=80, target_port=80)],
    )

    # Returning desired child resources triggers:
    # 1. Automatic ownerReference injection pointing to site
    # 2. Dynamic auto-watching on deployment and service kinds
    # 3. Server-Side Apply with fieldManager="starkite"
    # 4. Orphan pruning when items are removed from this list
    # 5. Inferred Ready condition in status.conditions
    return [child_dep, child_svc]

def finalize(site):
    # Runs before finalizer is stripped and resource is removed
    print("Performing pre-deletion cleanup for", site.metadata.name)
    return None

ctrl = k8s.controller(
    "staticsites",
    health_port = 8081,
    workers = 2,
)
ctrl.on_reconcile(reconcile)
ctrl.on_finalize(finalize, name = "tutorial.starkite.io/finalizer")
ctrl.run()
```

---

## Deploying Controllers to a Cluster

Once you have validated your controller script locally, you must deploy it to run continuously inside your Kubernetes cluster. Rather than requiring you to author complex deployment manifests and role-based access control (RBAC) configurations by hand, the Starkite CLI automates this process.

### Generating Manifests

The `kite kube gen-controller-artifacts` command inspects your Starlark script and generates a complete, self-contained Kubernetes manifest stream containing:
1. **Namespace**: A dedicated namespace to isolate your controller.
2. **ServiceAccount**: The identity your controller runs under.
3. **ClusterRole and Binding**: The RBAC permissions required by the controller to watch resources and apply modifications.
4. **Deployment**: A single-replica workload that executes your Starlark script within the cluster.

Run the generator and save the output to a file:

```bash
# Generate all deployment and RBAC manifests
kite kube gen-controller-artifacts \
    --controller ./max-replicas-controller.star \
    --image myregistry/max-replicas-controller:v1 \
    --namespace alice-system > deploy.yaml
```

### Applying to the Cluster

Deploy the generated manifests directly to your cluster using `kubectl`:

```bash
# Deploy the controller and its RBAC resources
kubectl apply -f deploy.yaml
```

The controller will start running in the `alice-system` namespace, automatically mounting the required cluster credentials and executing the Starlark reconcile loop as a background daemon.
