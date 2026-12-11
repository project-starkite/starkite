---
title: "k8s"
description: "Kubernetes resource management (Cloud edition)"
weight: 27
keywords: [k8s, kubernetes, cluster, pod, deployment, service, controller, webhook, config, apply]
---

!!! note "Cloud functionality"
    The `k8s` module is available in `kite` (all-in-one) and `kitecloud`. It is **not** available in `kitecmd` or `kiteai`. See [Infrastructure](../../infra/k8s-connect.md).

The `k8s` module provides full Kubernetes resource management — CRUD, high-level workloads, watches, logs, exec, port-forward, node operations, metrics, controllers, admission webhooks, and typed object constructors.

All functions that perform I/O accept a `timeout` kwarg (duration string, e.g., `"30s"`, `"5m"`). Most take an optional `namespace` kwarg; when omitted, the client's default namespace is used.

## Quick reference

- [CRUD & Inspection](#crud): `get`, `list`, `create`, `apply`, `delete`, `diff`, `evict`, `patch`, `label`, `annotate`, `status`, `event`, `events`, `validate`, `claims`, `pvcs`, `pvs`, `storage_classes`
- [Conditions & Finalizers](#conditions-and-finalizers): `k8s.condition.*`, `k8s.finalizer.*`, `k8s.is_deleting`
- [Watch & wait](#watch-and-wait): `watch`, `wait_for`
- [High-level workloads](#high-level-workloads): `deploy`, `run`, `expose`, `route`, `scale`, `autoscale`, `rollout`, `resize`, `set_image`, `set_env`, `set_resources`
- [Logs, exec, port-forward, copy](#logs-exec-port-forward-copy): `logs`, `logs_follow`, `exec`, `debug_pod`, `debug_node`, `triage`, `port_forward`, `k8s.port_forward.*`, `cp`
- [Describe](#describe): `describe`
- [Node operations](#node-operations): `drain`, `cordon`, `uncordon`, `taint`, `untaint`
- [Metrics](#metrics): `top_nodes`, `top_pods`
- [Context helpers](#context-helpers): `context`, `contexts`, `namespace_name`, `version`, `api_resources`, `explain`
- [Auth & certificates](#auth-and-certificates): `can_i`, `whoami`, `create_token`, `certificate_approve`, `certificate_deny`
- [Controllers](#controllers): `k8s.controller`, `k8s.controller.*`
- [Webhooks](#admission-webhooks): `k8s.webhook`, `k8s.webhook.*`
- [Client](#k8sclient): `k8s.config`, `k8s.client.*`
- [Object constructors & utils](#object-constructors): `k8s.obj.*`, `k8s.yaml`

## CRUD

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.get(kind, name, namespace="", timeout="")` | `AttrDict` | Get a single resource |
| `k8s.list(kind, namespace="", all_namespaces=False, labels="", fields="", timeout="")` | `list[AttrDict]` | List resources in a namespace or across all namespaces with optional label/field selectors |
| `k8s.create(manifest, namespace="", dry_run=False, timeout="")` | `AttrDict` or `list[AttrDict]` | Create resource(s) from a manifest (single `AttrDict`, or `list[AttrDict]` for list or multi-doc YAML) |
| `k8s.apply(manifest, namespace="", owner=None, field_manager="starkite", dry_run=False, force=False, prune=False, prune_labels={}, timeout="")` | `AttrDict` or `list[AttrDict]` | Apply resource(s) (server-side apply). Pass `owner` to inject `ownerReferences`; when `prune=True`, prunes omitted resources managed by `field_manager` matching `prune_labels` |
| `k8s.diff(manifest, namespace="", field_manager="starkite", timeout="")` | `struct` or `list[struct]` | Server-side apply dry-run diff against live cluster state (`name`, `kind`, `namespace`, `has_drift`, `drifted_fields`, `conflicts`, `diff`, `live`, `merged`) |
| `k8s.evict(name, namespace="", grace_period=-1, dry_run=False, timeout="")` | `struct` | Evict a Pod via `/eviction` subresource, honoring `PodDisruptionBudgets` (`evicted`, `name`, `namespace`, `dry_run`) |
| `k8s.delete(kind, name="", namespace="", labels="", ignore_not_found=False, wait=False, propagation="Background", dry_run=False, timeout="")` | `struct` | Delete resources by name or label selector with optional 404 suppression and termination wait (`deleted`, `count`, `not_found`) |
| `k8s.patch(kind, name, patch, namespace="", type="merge", dry_run=False, timeout="")` | `AttrDict` | Patch a resource. `type`: `"merge"`, `"strategic"`, or `"json"` |
| `k8s.label(kind, name, labels, namespace="", timeout="")` | `AttrDict` | Set labels on a resource (pass `None` as a key value to delete it) |
| `k8s.annotate(kind, name, annotations, namespace="", timeout="")` | `AttrDict` | Set annotations on a resource (pass `None` as a key value to delete it) |
| `k8s.status(obj, status, namespace="", timeout="")` | `AttrDict` | Update the status subresource of a resource. Pass the resource as `obj` and the new status dict as `status` |
| `k8s.event(obj, reason, message, type="Normal", namespace="")` | `AttrDict` | Emit a Kubernetes event attached to `obj`. `type` can be `"Normal"` or `"Warning"` |
| `k8s.events(target=None, kind="", name="", namespace="", all_namespaces=False, type="", reason="", since="", limit=0, labels="", fields="", timeout="")` | `list[struct]` | Query diagnostic event streams with dual-API normalization (`events.k8s.io/v1` and `core/v1`). Also accepts `obj` alias and positional `events(obj)` or `events(kind, name)` forms; returns immutable event `struct`s (`.regarding` `struct`, `.raw` `AttrDict`) sorted newest first |
| `k8s.validate(manifest, policy=None, expression="", strict=False)` | `struct` | Evaluate CEL validation policies or expressions against a manifest client-side prior to cluster submission (`valid`, `message`, `violations`) |
| `k8s.claims(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `resource.k8s.io/v1` `ResourceClaim` objects for Dynamic Resource Allocation (DRA) |
| `k8s.pvcs(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `PersistentVolumeClaim` objects |
| `k8s.pvs(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `PersistentVolume` objects |
| `k8s.storage_classes(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `StorageClass` objects |

### Example — status subresource update

```python
# Update the .status of a custom resource
obj = k8s.get("myapp", "demo", namespace="default")
k8s.status(obj, {"ready": True, "message": "initialized"}, namespace="default")
```

### Example — emitting a Kubernetes event

```python
deploy = k8s.get("deployment", "web", namespace="default")
k8s.event(deploy, reason="DriftCorrected", message="Replicas scaled down to policy limit", type="Normal")
```

### Example — querying diagnostic events

```python
# Query recent Warning events for a pod within the past 30 minutes
events = k8s.events(
    kind = "Pod",
    name = "llm-inference-76b9f47b-x8q2z",
    namespace = "production",
    type = "Warning",
    since = "30m",
)

for ev in events:
    print(ev.age, ev.type, ev.reason, ev.message, ev.count)

# Query events by binding directly to an object
pod = k8s.get("pod", "llm-inference-76b9f47b-x8q2z", namespace="production")
for ev in k8s.events(pod, since="1h"):
    print(ev.last_time, ev.reason, ev.regarding.name)
```

### Example — client-side admission validation via CEL

```python
# Evaluate a manifest against a CEL expression prior to applying
pod = k8s.obj.pod(name="test-pod", containers=[k8s.obj.container(name="app", image="alpine")])
result = k8s.validate(pod, expression="!object.spec.containers.exists(c, c.securityContext.?privileged.orValue(false))")
if not result.valid:
    print("Policy violations:", result.violations)
```

## Conditions and Finalizers

All `k8s.condition.*` and `k8s.finalizer.*` helpers are available both on `k8s` and symmetrically on explicit client objects (`client.condition.*`, `client.finalizer.*`), including `try_` variants.

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.condition.get(obj, type)` | `AttrDict` or `None` | Query a condition by `type` (e.g., `"Ready"`) from `obj.status.conditions` |
| `k8s.condition.set(obj, type, status="True", reason="", message="", observed_generation=True, namespace="", timeout="")` | `AttrDict` | Set or update a condition in `obj.status.conditions` and persist it via status subresource |
| `k8s.finalizer.has(obj, name)` | `bool` | Check if `name` is present in `obj.metadata.finalizers` |
| `k8s.finalizer.add(obj, name, namespace="", timeout="")` | `AttrDict` | Add a finalizer string to `obj.metadata.finalizers` via merge patch |
| `k8s.finalizer.remove(obj, name, namespace="", timeout="")` | `AttrDict` | Remove a finalizer string from `obj.metadata.finalizers` via merge patch |
| `k8s.is_deleting(obj)` | `bool` | Check if `obj.metadata.deletionTimestamp` is set |


## Watch and wait

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.watch(kind, namespace="", all_namespaces=False, labels="", timeout="", handler=None)` | `list[struct]` or `int` | Watch a resource kind across one or all namespaces. If `handler` is supplied, call `handler(event_type, obj)` per event and return event count; otherwise collect `struct(type, object)` items (`object` is `AttrDict`) |
| `k8s.wait_for(kind, name="", condition="ready", status="True", namespace="", labels="", predicate=None, timeout="3m")` | `struct` | Block until named or selector-matched resource(s) reach `condition == status` or satisfy custom `predicate(obj)` (`ready`, `resource`, `resources`, `message`) |

### Example — watch deployments in a namespace

```python
def on_event(event_type, obj):
    printf("%s: %s\n", event_type, obj.metadata.name)

k8s.watch("deployment", namespace="default", timeout="30s", handler=on_event)
```

### Example — wait for rollout

```python
result = k8s.wait_for("deployment", "web", condition="Available",
                      namespace="default", timeout="5m")
if result.ready:
    print("Deployment is ready")
```

## High-level workloads

### Deploy and run

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.deploy(name, image, replicas=1, port=0, namespace="", labels=None, env=None, timeout="")` | `struct` | Create a Deployment (`deployment`, `service`) |
| `k8s.run(name, image, command=None, namespace="", restart="Never", rm=False, timeout="3m")` | `struct` | Run a one-off Pod (`name`, `logs`) |
| `k8s.expose(kind, name, port, target_port=0, type="ClusterIP", namespace="", timeout="")` | `AttrDict` | Expose a resource as a Service |
| `k8s.route(name, gateway=, service=, port=, prefix="/", host="", namespace="", timeout="")` | `struct` | Create or update an HTTPRoute binding a Gateway (`string`, `KubeResource`, or `AttrDict`) to a Service backend (`route`, `gateway`, `service`, `port`, `prefix`, `namespace`) |

### Scale and rollout

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.scale(kind, name, replicas, namespace="", timeout="")` | `AttrDict` | Scale a resource to the given replica count |
| `k8s.autoscale(kind, name, min=1, max=10, cpu_percent=80, namespace="", timeout="")` | `AttrDict` | Create a HorizontalPodAutoscaler |
| `k8s.rollout(kind, name, action="status", namespace="", revision=0, wait=False, timeout="")` | `struct`, `list[struct]`, or `AttrDict` | Manage rollouts. `"status"` returns `struct(replicas, ready, updated, available, generation, observed_generation, complete)`; `"history"` returns `list[struct(revision, creation_timestamp, images, change_cause, current)]`; `"restart"`, `"pause"`, `"resume"`, `"undo"` return updated `AttrDict` (with optional `wait=True`) |
| `k8s.resize(name, container, cpu="", memory="", requests=None, limits=None, namespace="", timeout="30s")` | `AttrDict` | Resize CPU and memory allocations of a running container in-place without pod restart |

### Configuration

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.set_image(kind, name, container, image, namespace="", timeout="")` | `AttrDict` | Update the container image of a resource |
| `k8s.set_env(kind, name, env, namespace="", container="", timeout="")` | `AttrDict` | Set environment variables on a resource |
| `k8s.set_resources(kind, name, requests=None, limits=None, namespace="", container="", timeout="")` | `AttrDict` | Set resource requests and limits |

## Logs, exec, port-forward, copy

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.logs(name="", kind="", selector="", namespace="", container="", all_containers=False, tail=0, limit_bytes=10485760, since="", previous=False, timeout="")` | `string` or `dict` | Fetch logs from a pod, `kind/name` workload/service target, or label `selector`. Returns `string` for a single pod, or `dict` (`{pod: log}` / `{container: log}` / `{pod: {container: log}}`) for multi-pod or `all_containers=True` |
| `k8s.logs_follow(name, handler=, namespace="", container="", tail=0, timeout="")` | `int` | Stream logs, calling required keyword `handler(line)` per line (returning `False` stops early), returning delivered line count |
| `k8s.exec(name, command, namespace="", container="", stdin="", timeout="")` | `struct` | Run a command in a pod with optional `stdin` over KEP-4006 WebSocket with SPDY fallback (`stdout`, `stderr`, `code`) |
| `k8s.debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, copy_to="", share_processes=False, cleanup=None, namespace="", timeout="3m")` | `struct` | Attach an ephemeral container or clone the pod (`copy_to` with optional `share_processes`) for zero-shell diagnostics (`stdout`, `stderr`, `code`, `container`, `pod`, `copied_from`, `cleaned_up`). `cleanup` defaults to `True` when `command` is set and `False` otherwise |
| `k8s.debug_node(node, image="ubuntu", command=None, namespace="default", timeout="3m")` | `struct` | Run a privileged host-debugging pod mounting `/` at `/host` on a node with guaranteed cleanup (`stdout`, `stderr`, `code`, `pod`, `node`, `namespace`, `cleaned_up`). Requires `--sandbox-call-allow=k8s.admin` (or unconfined) |
| `k8s.triage(kind, name="", namespace="", timeout="")` | `struct` | Diagnose workload or pod failures including scheduling, OOMKilled, crash loops, image pull errors, mount errors, and probe failures with guidance (`is_healthy`, `kind`, `name`, `namespace`, `primary_reason`, `exit_code`, `restart_count`, `failed_probe`, `previous_logs`, `events`, `guidance`) |
| `k8s.port_forward(name, port, local_port=0, namespace="", kind="")` | `k8s.port_forward` | Forward a local port to a pod, `svc/`, `deploy/`, or `statefulset/` Ready pod port (resolving Service `targetPort`) over WebSocket/SPDY fallback |
| `k8s.cp(pod, src, dst, namespace="", container="", timeout="")` | `struct` | Copy single files or directories to/from a pod over WebSocket/SPDY fallback (`files`, `bytes`, `direction`, `dry_run`, `source`). Windows drive paths (`C:\...`) and `\\` UNC paths stay local |

## k8s.port_forward

The active port-forward session handle returned by `k8s.port_forward(...)`.

### Properties

| Property | Type | Description |
|----------|------|-------------|
| `k8s.port_forward.local_port` | `int` | Bound local TCP port for the active port-forward session |

### Methods

| Method | Returns | Description |
|--------|---------|-------------|
| `k8s.port_forward.stop()` | `None` | Close the port-forward session and release the local listener (idempotent) |

### Example — tail logs

```python
def handle_line(line):
    if "ERROR" in line:
        printf("!! %s\n", line)

k8s.logs_follow("web-abc123", handler=handle_line, namespace="default", tail=100)
```

### Example — exec into a pod

```python
result = k8s.exec("web-abc123", ["cat", "/etc/hostname"], namespace="default")
print(result.stdout)
```

### Example — zero-shell diagnostics with ephemeral containers

```python
# Attach an ephemeral debug container to a distroless pod
result = k8s.debug_pod(
    "auth-service-xyz",
    image = "nicolaka/netshoot",
    target_container = "auth",
    command = ["tcpdump", "-i", "any", "-c", "5", "port", "8080"],
    namespace = "default",
)
print("Exit code:", result.code)
print(result.stdout)
```

### Example — copy a file out of a pod

```python
k8s.cp("web-abc123", "web-abc123:/var/log/app.log", "./local-app.log",
       namespace="default")
```

## Describe

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.describe(kind, name, namespace="", timeout="")` | `struct` | Return detailed description of a resource (`resource` `AttrDict`, `conditions` `list[AttrDict]`, `events` `list[struct]`) |

```python
info = k8s.describe("pod", "web-abc123", namespace="default")
print("Pod Phase:", info.resource.status.phase)
```

## Node operations

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.drain(node, force=False, ignore_daemonsets=False, delete_emptydir_data=False, grace_period=-1, dry_run=False, timeout="3m")` | `struct` | Drain a node by evicting evictable pods via `/eviction` subresources with PDB retry handling (`node`, `evicted`, `errors`) |
| `k8s.cordon(node, dry_run=False, timeout="")` | `AttrDict` | Mark a node unschedulable |
| `k8s.uncordon(node, dry_run=False, timeout="")` | `AttrDict` | Re-enable scheduling on a node |
| `k8s.taint(node, key, value="", effect="NoSchedule", dry_run=False, timeout="")` | `AttrDict` | Add a taint to a node. `effect`: `"NoSchedule"`, `"PreferNoSchedule"`, or `"NoExecute"` |
| `k8s.untaint(node, key, dry_run=False, timeout="")` | `AttrDict` | Remove a taint from a node by key |

### Example — roll a node

```python
k8s.cordon("node-01")
k8s.drain("node-01", ignore_daemonsets=True, timeout="5m")
# ... maintenance ...
k8s.uncordon("node-01")
```

## Metrics

Queries `metrics.k8s.io/v1` (with `v1beta1` fallback) when Metrics Server is installed, falling back to node allocatable/capacity and summed container requests with `metrics_available=False` when absent.

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.top_nodes(sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage (`cpu_usage`, `memory_usage`, `cpu_percent`, `memory_percent`, `metrics_available`) plus `capacity` and `allocatable` (`AttrDict`) per node |
| `k8s.top_pods(namespace="", all_namespaces=False, labels="", containers=False, sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage and summed requests per pod (`name`, `namespace`, `status`, `cpu_usage`, `memory_usage`, `cpu_request`, `memory_request`, `metrics_available`, `containers`) |

### Example

```python
for pod in k8s.top_pods(namespace="default", sort_by="cpu"):
    printf("%s  cpu=%s  mem=%s\n",
           pod.name, pod.cpu_request, pod.memory_request)
```

## Context helpers

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.context()` | `string` | Current kubeconfig context name |
| `k8s.contexts(kubeconfig="")` | `struct` | List available kubeconfig contexts offline without cluster calls (`current`, `contexts` list of `name`, `cluster`, `user`, `namespace`, `current`; requires `fs.read`) |
| `k8s.namespace_name()` | `string` | Default namespace for the current context |
| `k8s.version()` | `struct` | Kubernetes server version info (`major`, `minor`, `git_version`, `platform`) |
| `k8s.api_resources()` | `list[struct]` | Available API resources (`name`, `kind`, `group_version`, `namespaced`, `verbs`) |
| `k8s.explain(kind, field="", recursive=False, timeout="")` | `struct` | Inspect OpenAPI v3 schema docs for a kind or dotted field path (`kind`, `group`, `version`, `field`, `type`, `description`, `required`, `fields`) |

```python
print("context:", k8s.context())
print("default namespace:", k8s.namespace_name())
print("server version:", k8s.version().git_version)
```

## Auth and certificates

`k8s.create_token`, `k8s.certificate_approve`, and `k8s.certificate_deny` require explicit `--sandbox-call-allow=k8s.admin` (not granted by `--sandbox-net-allow`).

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.can_i(verb, resource, name="", namespace="", subresource="", group="", user="", groups=None, timeout="")` | `struct` | Check RBAC authorization via `SelfSubjectAccessReview` or impersonated `SubjectAccessReview` (`allowed`, `denied`, `reason`, `evaluation_error`) |
| `k8s.whoami(timeout="")` | `struct` | Inspect current authenticated identity via `SelfSubjectReview` (`username`, `uid`, `groups`, `extra`) |
| `k8s.create_token(service_account, namespace="", duration="1h", audiences=None, bound_pod="", bound_pod_uid="", timeout="")` | `struct` | Mint a bound ServiceAccount token via `TokenRequest` (`token`, `expiration_timestamp`, `service_account`, `namespace`; requires `k8s.admin`) |
| `k8s.certificate_approve(name, message="", reason="", timeout="")` | `struct` | Approve a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) |
| `k8s.certificate_deny(name, message="", reason="", timeout="")` | `struct` | Deny a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) |

```python
identity = k8s.whoami()
print("authenticated as:", identity.username)
perm = k8s.can_i("create", "deployments", namespace="production")
if perm.allowed:
    print("deploy permitted")
```

## Controllers

`k8s.controller()` constructs a composable controller runtime over a resource kind (available identically at module level via `k8s.controller(...)` and on explicit clients via `client.controller(...)`). Register lifecycle hooks, watches, filters, retries, and leader election methods on the controller object before calling `ctrl.run()` or `ctrl.start()`.

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)` | `k8s.controller` | Create a composable Kubernetes controller for the given resource kind |

Constructor parameters:

- `kind` (`string`, required positional): Resource kind, plural resource, group-qualified name (`deployments.apps`), or alias to watch.
- `namespace` (`string`, default `""`): Scope watches and child operations to a namespace (defaults to client namespace when the kind is namespaced).
- `labels` (`string`, default `""`): Label selector (e.g. `"app=web"`).
- `field_selector` (`string`, default `""`): Field selector (e.g. `"metadata.name=demo"`).
- `poll` (`duration string`, default `""`): Periodic reconciliation interval (e.g. `"30s"`).
- `workers` (`int`, default `1`): Number of concurrent workqueue workers.
- `health_port` (`int`, default `0`): Port for embedded `/healthz` and `/readyz` HTTP probe server (`0` disables).
- `generation_changed` (`bool`, default `True`): Skip `MODIFIED` events when `.metadata.generation` is non-zero and unchanged.
- `auto_status` (`bool`, default `True`): Smart `Ready` condition and event ownership (`k8s.status()`/`condition.set()` overrides automatic `Ready=True`; unchanged generations skip redundant `/status` patches and `Reconciled` events).

## k8s.controller

The composable controller object returned by `k8s.controller(...)` and `client.controller(...)`.

### Methods

| Method | Returns | Description |
|--------|---------|-------------|
| `k8s.controller.on_reconcile(fn)` | `None` | Register active-object reconcile handler `fn(obj)` (called only when `deletionTimestamp` is unset and event is not `DELETED`; returns `None`, requeue duration string, or `list[KubeResource]`) |
| `k8s.controller.on_finalize(fn, name="")` | `None` | Register teardown handler `fn(obj)` run when `deletionTimestamp` is set (`name` defaults to `<resource>.<group>/finalizer` or `<resource>/finalizer`) |
| `k8s.controller.on_create(fn)` | `None` | Register edge-triggered `ADDED` handler `fn(obj)` |
| `k8s.controller.on_update(fn)` | `None` | Register edge-triggered `MODIFIED` handler `fn(old, new)` with cached prior object |
| `k8s.controller.on_delete(fn)` | `None` | Register `DELETED` notification handler `fn(obj)` |
| `k8s.controller.watch(kind, map=None)` | `None` | Watch owned child resources (`map=None`) or secondary unowned resources mapped via `map(obj)` returning parent keys (`"ns/name"` or `{"name", "namespace"}`) |
| `k8s.controller.filter(fn)` | `None` | Register pre-enqueue predicate `fn(event, obj) -> bool` |
| `k8s.controller.leader_election(id="", namespace="", identity="")` | `None` | Enable `coordination.k8s.io/v1` `Lease` HA leader election (`id` defaults to `<kind>-controller`) |
| `k8s.controller.retry(max_retries=5, backoff="5s")` | `None` | Configure workqueue exponential retry cap and base backoff duration |
| `k8s.controller.run()` | `None` | Start the controller and block until interrupted (`SIGINT`/`SIGTERM`) or `stop()` |
| `k8s.controller.start()` | `None` | Start the controller in the background |
| `k8s.controller.stop()` | `None` | Shut down a running controller and wait for watches, queue, workers, and health server to drain |

### Substrate Automation Features

When using `ctrl.on_reconcile(fn)`:
* **Functional Child Returns**: When `fn(obj)` returns a list of child resources (e.g., `return [child_dep, child_svc]`), the runtime automatically injects `ownerReferences`, spawns auto-watches on child kinds, applies children via Server-Side Apply (`fieldManager="starkite"`), and prunes omitted children.
* **Smart Status & Event Ownership (`auto_status=True`)**: If a handler updates status explicitly with `k8s.status()` or `k8s.condition.set()`, automatic `Ready=True` writes are skipped. Unchanged poll ticks where `Ready=True` (`reason="Reconciled"`) already matches the current generation also skip redundant `/status` updates and `Normal/Reconciled` events. Set `auto_status=False` for resources without a `/status` subresource.
* **Loop Immunity**: Built-in self-echo suppression prevents status/finalizer patches made by the controller from triggering infinite reconciliation loops.
* **Dynamic Readiness Probes**: Under leader election, `/readyz` responds with `200 OK` on the active leader and `503 Service Unavailable` on standby replicas until failover occurs.

### Example — Operator with Child Reconciliation and Finalizer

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
    return [child_dep]

def finalize(site):
    print("Executing teardown for %s" % site.metadata.name)

ctrl = k8s.controller(
    "staticsites",
    health_port = 8081,
    poll = "30s",
    workers = 2,
)
ctrl.on_reconcile(reconcile)
ctrl.on_finalize(finalize, name = "tutorial.starkite.io/finalizer")
ctrl.run()
```

## Admission Webhooks

`k8s.webhook()` creates a composable multi-route HTTPS server that handles Kubernetes `AdmissionReview` requests, exposes a built-in `GET /healthz` readiness/liveness endpoint, and hot-reloads rotated TLS certificates dynamically without restarting.

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.webhook(tls_cert=, tls_key=, port=9443, host="")` | `k8s.webhook` | Create a multi-route TLS admission webhook server |

Constructor parameters:

- `port` (`int`, default `9443`): HTTPS listener port (`0` selects an ephemeral port readable via `wh.port()`).
- `host` (`string`, default `""`): Bind host interface (empty binds all interfaces).
- `tls_cert` (`string`, required): Path to TLS certificate PEM file (permission-gated `fs.read`).
- `tls_key` (`string`, required): Path to TLS private key PEM file (permission-gated `fs.read`).

## k8s.webhook

The multi-route TLS admission server returned by `k8s.webhook(...)`.

### Methods

| Method | Returns | Description |
|--------|---------|-------------|
| `k8s.webhook.validate(path, fn)` | `None` | Register validating webhook handler `fn(obj)` on URL path (returning `bool` or `{"allowed": bool, "message": str}`) |
| `k8s.webhook.mutate(path, fn)` | `None` | Register mutating webhook handler `fn(obj)` on URL path (returning modified dict/`AttrDict`, or `None` for no patch) |
| `k8s.webhook.serve()` | `None` | Start the HTTPS server and block until interrupted (`SIGINT`/`SIGTERM`) or `shutdown()` |
| `k8s.webhook.start()` | `None` | Start the HTTPS server in the background |
| `k8s.webhook.shutdown(timeout="")` | `None` | Gracefully drain active connections and shut down the server |
| `k8s.webhook.port()` | `int` | Return the bound TCP port (useful when started with `port=0`) |

### Validating & Mutating Routes

A single webhook server can mount any combination of validating and mutating endpoints alongside `GET /healthz`:

```python
def validate_deployment(obj):
    if obj.spec.replicas > 10:
        return {"allowed": False, "message": "max 10 replicas"}
    if not obj.metadata.labels.get("team"):
        return False
    return True

def mutate_deployment(obj):
    if not obj.metadata.get("labels"):
        obj["metadata"]["labels"] = {}
    obj["metadata"]["labels"]["managed-by"] = "starkite"
    return obj

wh = k8s.webhook(
    port = 9443,
    tls_cert = "/certs/tls.crt",
    tls_key = "/certs/tls.key",
)
wh.validate("/validate", validate_deployment)
wh.mutate("/mutate", mutate_deployment)
wh.serve()
```

### AttrDict Object Access

Objects passed to webhook handlers are AttrDicts with both dot-access and bracket-access:

```python
# Dot-access for reading (convenient)
name = obj.metadata.name
replicas = obj.spec.replicas
labels = obj.metadata.labels

# Bracket-access for reading and writing
obj["metadata"]["labels"]["key"] = "value"
obj["spec"]["replicas"] = 3
```

Nested maps share the same underlying data — mutations via bracket notation on a nested AttrDict propagate to the parent object automatically.

See the [webhooks guide](../../infra/k8s-webhooks.md) for a full end-to-end workflow including `gen-webhook-artifacts`.

## Object constructors

The `k8s.obj` namespace provides declarative constructors for building validated Kubernetes resource manifests and sub-objects programmatically. Every constructor also accepts an optional positional base (YAML string, `dict`, or existing `KubeResource` of the same kind) whose fields are cloned and overridden by keyword arguments; map fields (`labels`, `annotations`, `data`, `string_data`) merge onto the base rather than replacing untouched keys.

### Resource constructors

| Constructor | Returns | Description |
|-------------|---------|-------------|
| `k8s.obj.deployment(name, replicas=1, containers=[], resource_claims=[], priority_class_name="", labels={}, annotations={}, selector={}, template=None)` | `KubeResource` | Construct a Deployment manifest |
| `k8s.obj.service(name, ports=[], selector={}, type="ClusterIP", traffic_distribution="", ip_families=[], ip_family_policy="", internal_traffic_policy="", external_traffic_policy="", load_balancer_class="", labels={}, annotations={})` | `KubeResource` | Construct a Service manifest |
| `k8s.obj.pod_disruption_budget(name, min_available=None, max_unavailable=None, selector={}, unhealthy_pod_eviction_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `policy/v1` `PodDisruptionBudget` manifest (alias `k8s.obj.pdb`) |
| `k8s.obj.config_map(name, data={}, binary_data={}, from_files=None, from_env_file="", labels={}, annotations={})` | `KubeResource` | Construct a ConfigMap manifest; `from_files` routes UTF-8 to `data` and non-UTF-8 to base64 `binaryData`, and `from_env_file` loads `KEY=value` pairs (both enforce `fs.read` permissions) |
| `k8s.obj.secret(name, data={}, string_data={}, from_files=None, from_env_file="", tls=None, type="Opaque", labels={}, annotations={})` | `KubeResource` | Construct a Secret manifest; `from_files`/`from_env_file` base64-encode values into `data`, and `tls={"cert": ..., "key": ...}` builds a `kubernetes.io/tls` Secret (all enforce `fs.read` permissions) |
| `k8s.obj.pod(name, containers=[], resource_claims=[], restart_policy="Always", host_users=True, priority_class_name="", runtime_class_name="", scheduling_group={}, topology_spread_constraints=[], image_pull_secrets=[], labels={}, annotations={})` | `KubeResource` | Construct a Pod manifest |
| `k8s.obj.job(name, containers=[], resource_claims=[], completions=1, parallelism=1, completion_mode="", backoff_limit_per_index=0, max_failed_indexes=0, pod_failure_policy={}, success_policy={}, managed_by="", suspend=False, pod_replacement_policy="", scheduling={}, labels={}, annotations={})` | `KubeResource` | Construct a `batch/v1` Job manifest |
| `k8s.obj.cron_job(name, schedule, job_template=None, containers=[], resource_claims=[], time_zone="", starting_deadline_seconds=0, suspend=False, labels={}, annotations={})` | `KubeResource` | Construct a `batch/v1` CronJob manifest |
| `k8s.obj.stateful_set(name, service_name="", replicas=1, containers=[], resource_claims=[], pod_management_policy="", pvc_retention_policy={}, ordinals={}, labels={}, annotations={})` | `KubeResource` | Construct an `apps/v1` StatefulSet manifest |
| `k8s.obj.daemon_set(name, containers=[], resource_claims=[], labels={}, annotations={})` | `KubeResource` | Construct a DaemonSet manifest |
| `k8s.obj.ingress(name, rules=[], tls=[], ingress_class_name="", labels={}, annotations={})` | `KubeResource` | Construct an Ingress manifest |
| `k8s.obj.ingress_class(name, controller="", parameters={}, labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `IngressClass` manifest |
| `k8s.obj.service_cidr(name, cidrs=[], labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `ServiceCIDR` manifest |
| `k8s.obj.ip_address(name, parent_ref, labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `IPAddress` manifest |
| `k8s.obj.network_policy(name, pod_selector={}, ingress=[], egress=[], policy_types=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `NetworkPolicy` manifest |
| `k8s.obj.endpoint_slice(name, address_type, endpoints=[], ports=[], labels={}, annotations={})` | `KubeResource` | Construct a `discovery.k8s.io/v1` `EndpointSlice` manifest |
| `k8s.obj.horizontal_pod_autoscaler(name, scale_target_ref, max_replicas, min_replicas=1, metrics=[], behavior={}, namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `autoscaling/v2` `HorizontalPodAutoscaler` manifest |
| `k8s.obj.persistent_volume(name, capacity={}, storage="", access_modes=[], storage_class_name="", volume_attributes_class="", reclaim_policy="Retain", host_path={}, nfs={}, csi={}, labels={}, annotations={})` | `KubeResource` | Construct a PersistentVolume manifest (cluster-scoped) |
| `k8s.obj.persistent_volume_claim(name, access_modes=[], storage="", storage_class_name="", volume_attributes_class="", volume_name="", selector={}, data_source={}, data_source_ref={}, labels={}, annotations={})` | `KubeResource` | Construct a PersistentVolumeClaim manifest |
| `k8s.obj.storage_class(name, provisioner="", volume_binding_mode="", reclaim_policy="", allow_volume_expansion=False, parameters={}, mount_options=[], labels={}, annotations={})` | `KubeResource` | Construct a StorageClass manifest (cluster-scoped) |
| `k8s.obj.volume_attributes_class(name, driver_name, parameters={}, labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `VolumeAttributesClass` manifest (alias `k8s.obj.vac`) |
| `k8s.obj.csi_driver(name, attach_required=False, pod_info_on_mount=False, volume_lifecycle_modes=[], storage_capacity=False, fs_group_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `CSIDriver` manifest |
| `k8s.obj.csi_storage_capacity(name, storage_class_name, capacity="", maximum_volume_size="", node_topology={}, labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `CSIStorageCapacity` manifest |
| `k8s.obj.namespace(name, labels={}, annotations={})` | `KubeResource` | Construct a Namespace manifest |
| `k8s.obj.service_account(name, labels={}, annotations={})` | `KubeResource` | Construct a ServiceAccount manifest |
| `k8s.obj.role(name, rules=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `Role` manifest |
| `k8s.obj.cluster_role(name, rules=[], aggregation_rule={}, labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `ClusterRole` manifest (cluster-scoped) |
| `k8s.obj.role_binding(name, role_ref, subjects=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `RoleBinding` manifest |
| `k8s.obj.cluster_role_binding(name, role_ref, subjects=[], labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `ClusterRoleBinding` manifest (cluster-scoped) |
| `k8s.obj.priority_class(name, value, global_default=False, description="", preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1` `PriorityClass` manifest (cluster-scoped, alias `k8s.obj.pc`) |
| `k8s.obj.workload(name, pod_group_templates, controller_ref={}, composite_pod_group_templates=[], labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1beta1` `Workload` manifest |
| `k8s.obj.pod_group(name, scheduling_policy, parent_composite_pod_group_name="", workload_ref={}, scheduling_constraints={}, resource_claims=[], priority_class_name="", priority=0, preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1beta1` `PodGroup` manifest |
| `k8s.obj.composite_pod_group(name, workload_ref, scheduling_policy, parent_composite_pod_group_name="", scheduling_constraints={}, priority_class_name="", priority=0, preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1alpha3` `CompositePodGroup` manifest |
| `k8s.obj.runtime_class(name, handler, overhead={}, scheduling={}, labels={}, annotations={})` | `KubeResource` | Construct a `node.k8s.io/v1` `RuntimeClass` manifest |
| `k8s.obj.lease(name, holder_identity="", lease_duration_seconds=0, acquire_time="", renew_time="", lease_transitions=0, strategy="", preferred_holder="", labels={}, annotations={})` | `KubeResource` | Construct a `coordination.k8s.io/v1` `Lease` manifest |
| `k8s.obj.lease_candidate(name, lease_name, binary_version, strategy, ping_time="", renew_time="", emulation_version="", labels={}, annotations={})` | `KubeResource` | Construct a `coordination.k8s.io/v1beta1` `LeaseCandidate` manifest |
| `k8s.obj.certificate_signing_request(name, request, signer_name, expiration_seconds=0, usages=[], labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `CertificateSigningRequest` manifest (alias `k8s.obj.csr`) |
| `k8s.obj.cluster_trust_bundle(name, trust_bundle, signer_name="", labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `ClusterTrustBundle` manifest |
| `k8s.obj.pod_certificate_request(name, signer_name, pod_name, pod_uid, service_account_name, service_account_uid, node_name, node_uid, stub_pkcs10_request, max_expiration_seconds=0, unverified_user_annotations={}, labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `PodCertificateRequest` manifest |
| `k8s.obj.resource_quota(name, hard={}, scopes=[], scope_selector={}, labels={}, annotations={})` | `KubeResource` | Construct a `v1` `ResourceQuota` manifest (alias `k8s.obj.quota`) |
| `k8s.obj.limit_range(name, limits=[], labels={}, annotations={})` | `KubeResource` | Construct a `v1` `LimitRange` manifest |
| `k8s.obj.device_class(name, selectors=[], config=[], extended_resource_name="", labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `DeviceClass` (cluster-scoped) |
| `k8s.obj.device_taint_rule(name, taint, device_selector={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `DeviceTaintRule` manifest |
| `k8s.obj.resource_claim(name, device_class="", count=1, allocation_mode="", device_tolerations=[], selectors=[], devices={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceClaim` |
| `k8s.obj.resource_claim_template(name, spec=None, claim_metadata={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceClaimTemplate` |
| `k8s.obj.resource_slice(name, node_name="", node_selector={}, all_nodes=False, per_device_node_selection=False, driver="", pool={}, devices=[], shared_counters=[], labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceSlice` |
| `k8s.obj.flow_schema(name, priority_level_configuration, matching_precedence=0, distinguisher_method={}, rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `flowcontrol.apiserver.k8s.io/v1` `FlowSchema` manifest |
| `k8s.obj.priority_level_configuration(name, type, limited={}, exempt={}, labels={}, annotations={})` | `KubeResource` | Construct a `flowcontrol.apiserver.k8s.io/v1` `PriorityLevelConfiguration` manifest |
| `k8s.obj.crd(group, version, kind, plural, scope="Namespaced", spec={}, status={})` | `CRDResource` | Construct a CustomResourceDefinition manifest |
| `k8s.obj.gateway_class(name, controller_name, description="", parameters_ref={}, labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `GatewayClass` manifest (cluster-scoped) |
| `k8s.obj.gateway(name, gateway_class, listeners=[], addresses=[], infrastructure={}, labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `Gateway` manifest |
| `k8s.obj.http_route(name, parent_refs=[], hostnames=[], rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `HTTPRoute` manifest |
| `k8s.obj.grpc_route(name, parent_refs=[], hostnames=[], rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `GRPCRoute` manifest |
| `k8s.obj.reference_grant(name, from_refs=[], to_refs=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1beta1` `ReferenceGrant` manifest (emits `spec.from` and `spec.to`; `from` and `to` also accepted from YAML/dict) |
| `k8s.obj.validating_admission_policy(name, failure_policy="Fail", match_constraints={}, match_conditions=[], validations=[], audit_annotations=[], variables=[], param_kind={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicy` manifest (cluster-scoped, alias `k8s.obj.vap`) |
| `k8s.obj.validating_admission_policy_binding(name, policy_name, param_ref={}, match_resources={}, validation_actions=["Deny"], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicyBinding` manifest (cluster-scoped) |
| `k8s.obj.mutating_admission_policy(name, failure_policy="Fail", match_constraints={}, match_conditions=[], mutations=[], reinvocation_policy="", variables=[], param_kind={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingAdmissionPolicy` manifest (cluster-scoped, alias `k8s.obj.map`) |
| `k8s.obj.mutating_admission_policy_binding(name, policy_name, param_ref={}, match_resources={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingAdmissionPolicyBinding` manifest (cluster-scoped) |
| `k8s.obj.validating_webhook_config(name, webhooks=[], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingWebhookConfiguration` manifest (cluster-scoped) |
| `k8s.obj.mutating_webhook_config(name, webhooks=[], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingWebhookConfiguration` manifest (cluster-scoped) |

### Sub-object constructors

| Constructor | Returns | Description |
|-------------|---------|-------------|
| `k8s.obj.pod_spec(containers, init_containers=[], volumes=[], restart_policy="Always", node_selector={}, tolerations=[], affinity=None, service_account="", host_network=False, dns_policy="", security_context=None, resource_claims=[], host_users=True, priority_class_name="", runtime_class_name="", topology_spread_constraints=[], image_pull_secrets=[], termination_grace_period_seconds=0, share_process_namespace=False, scheduling_gates=[], scheduling_group={}, readiness_gates=[], os={})` | `KubeResource` | Reusable PodSpec definition |
| `k8s.obj.pod_template(containers, init_containers=[], volumes=[], restart_policy="", node_selector={}, tolerations=[], affinity=None, service_account="", host_network=False, dns_policy="", security_context=None, resource_claims=[], host_users=True, priority_class_name="", runtime_class_name="", scheduling_group={}, labels={}, annotations={})` | `KubeResource` | Pod template specification with metadata and PodSpec fields |
| `k8s.obj.container(name, image, ports=[], env=[], env_from=[], command=[], args=[], volume_mounts=[], resources=None, claims=[], resize_policy=[], restart_policy="", liveness_probe=None, readiness_probe=None, startup_probe=None, working_dir="", image_pull_policy="", security_context=None, lifecycle={}, termination_message_policy="")` | `KubeResource` | Container specification |
| `k8s.obj.container_port(container_port, name="", protocol="TCP", host_port=0)` | `KubeResource` | Container port definition |
| `k8s.obj.service_port(port, target_port=0, name="", protocol="TCP", node_port=0)` | `KubeResource` | Service port definition |
| `k8s.obj.ingress_rule(host="", paths={})` | `KubeResource` | Ingress rule mapping host to HTTP paths |
| `k8s.obj.ingress_path(path, backend, path_type="Prefix")` | `KubeResource` | Ingress HTTP path entry |
| `k8s.obj.env_var(name, value="", value_from={})` | `KubeResource` | Environment variable definition |
| `k8s.obj.env_from(config_map_ref={}, secret_ref={}, prefix="")` | `KubeResource` | Environment variable source from ConfigMap or Secret |
| `k8s.obj.resource_requirements(requests={}, limits={}, claims=[])` | `KubeResource` | Resource requests, limits, and claim bindings |
| `k8s.obj.probe(http_get={}, tcp_socket={}, exec={}, grpc={}, initial_delay_seconds=0, period_seconds=10, timeout_seconds=1, failure_threshold=3, termination_grace_period_seconds=0)` | `KubeResource` | Health probe configuration |
| `k8s.obj.toleration(key="", operator="Equal", value="", effect="", toleration_seconds=0)` | `KubeResource` | Pod scheduling toleration entry |
| `k8s.obj.affinity(node_affinity={}, pod_affinity={}, pod_anti_affinity={})` | `KubeResource` | Pod scheduling affinity rules |
| `k8s.obj.policy_rule(api_groups, resources, verbs)` | `KubeResource` | RBAC PolicyRule definition for Roles and ClusterRoles |
| `k8s.obj.subject(kind, name, namespace="", api_group="")` | `KubeResource` | RBAC binding subject (ServiceAccount, User, or Group) |
| `k8s.obj.role_ref(name, kind="Role", api_group="rbac.authorization.k8s.io")` | `KubeResource` | RBAC RoleRef target for RoleBindings and ClusterRoleBindings |
| `k8s.obj.security_context(run_as_user=0, run_as_group=0, run_as_non_root=False, read_only_root_filesystem=False, privileged=False, allow_privilege_escalation=False, capabilities={}, se_linux_options={}, seccomp_profile={}, apparmor_profile={}, fs_group=0, fs_group_change_policy="", windows_options={})` | `KubeResource` | Pod or container security context (`read_only_root` is also accepted as an alias for `read_only_root_filesystem`) |
| `k8s.obj.volume(name, pvc=None, claim_name="", config_map=None, secret=None, empty_dir=None, ephemeral=None, host_path={}, nfs={}, csi={}, projected={}, downward_api={})` | `KubeResource` | Pod volume definition with ergonomic shortcuts for PVCs, ConfigMaps, Secrets, EmptyDir, and Ephemeral volumes |
| `k8s.obj.volume_mount(name, mount_path, sub_path="", sub_path_expr="", read_only=False, mount_propagation="", recursive_read_only="")` | `KubeResource` | Container volume mount specification |
| `k8s.obj.limit_range_item(type, max={}, min={}, default={}, default_request={}, max_limit_request_ratio={})` | `KubeResource` | LimitRange item specification for containers, pods, or PVCs |

### Example — construct and apply workload

```python
# Construct Deployment and Service with typed constructors
dep = k8s.obj.deployment(
    name = "web",
    replicas = 3,
    labels = {"app": "web", "tier": "frontend"},
    containers = [
        k8s.obj.container(
            name = "nginx",
            image = "nginx:1.27",
            ports = [k8s.obj.container_port(container_port=80, name="http")],
            env = [
                k8s.obj.env_var(name="PORT", value="80"),
                k8s.obj.env_var(name="ENV", value="production"),
            ],
            readiness_probe = k8s.obj.probe(http_get={"path": "/", "port": 80}, initial_delay_seconds=5),
        ),
    ],
)

svc = k8s.obj.service(
    name = "web",
    labels = {"app": "web"},
    selector = {"app": "web"},
    ports = [
        k8s.obj.service_port(port=80, target_port=80, name="http"),
    ],
)

# Apply directly using Server-Side Apply
k8s.apply([dep, svc], namespace="default")
```

### Example — resource quota and limit range

```python
# Construct LimitRange with container defaults and constraints
limits = k8s.obj.limit_range(
    name = "team-limits",
    limits = [
        k8s.obj.limit_range_item(
            type = "Container",
            default = {"cpu": "500m", "memory": "256Mi"},
            default_request = {"cpu": "100m", "memory": "128Mi"},
            max = {"cpu": "2", "memory": "1Gi"},
            min = {"cpu": "50m", "memory": "64Mi"},
        ),
    ],
)

# Construct ResourceQuota for namespace hard limits
quota = k8s.obj.resource_quota(
    name = "team-quota",
    hard = {
        "requests.cpu": "4",
        "requests.memory": "8Gi",
        "limits.cpu": "8",
        "limits.memory": "16Gi",
        "pods": "10",
    },
)

# Apply both resources to target namespace
k8s.apply([limits, quota], namespace="team-a")
```

### `k8s.obj.crd()`

Constructs a CustomResourceDefinition manifest.

| Parameter | Type | Default | Description |
|-----------|------|---------|-------------|
| `group` | `string` | *required* | API group for the CRD (e.g., `"example.io"`) |
| `version` | `string` | *required* | API version (e.g., `"v1"`, `"v1alpha1"`) |
| `kind` | `string` | *required* | Resource kind in PascalCase (e.g., `"MyApp"`) |
| `plural` | `string` | *required* | Plural name used in API paths (e.g., `"myapps"`) |
| `scope` | `string` | `"Namespaced"` | `"Namespaced"` or `"Cluster"` |
| `spec` | `dict` | `{}` | Schema fields for the `spec` section. Each key maps to `{"type": "<type>"}` with optional `"required"` and `"default"` |
| `status` | `dict` | `{}` | Schema fields for the `status` subresource, same format as `spec` |

**Spec and status schema format:**

Each field is a dict entry where the key is the field name and the value describes the type and constraints:

```python
{
    "fieldName": {"type": "string"},                          # simple field
    "replicas":  {"type": "integer", "default": 1},           # with default
    "image":     {"type": "string", "required": True},        # required field
    "ready":     {"type": "boolean"},                         # boolean field
}
```

Supported types: `"string"`, `"integer"`, `"boolean"`, `"number"`, `"array"`, `"object"`.

**Example — define and apply a CRD:**

```python
crd = k8s.obj.crd(
    group = "example.io",
    version = "v1",
    kind = "MyApp",
    plural = "myapps",
    scope = "Namespaced",
    spec = {
        "image": {"type": "string", "required": True},
        "replicas": {"type": "integer", "default": 1},
    },
    status = {
        "ready": {"type": "boolean"},
        "message": {"type": "string"},
    },
)

# Apply the CRD to the cluster
k8s.apply(crd)

# Print the generated YAML for review
print(k8s.yaml(crd))
```

### Example — Dynamic Resource Allocation (DRA)

Dynamic Resource Allocation (`resource.k8s.io/v1`) allocates accelerators, GPUs, and hardware devices dynamically via scheduler-evaluated claims:

```python
# 1. Define cluster-level device class
gpu_class = k8s.obj.device_class(
    name = "gpu.nvidia.com",
    selectors = [
        {"cel": {"expression": "device.capacity.memory >= 40Gi"}}
    ],
)
k8s.apply(gpu_class)

# 2. Define resource claim requesting hardware allocation
claim = k8s.obj.resource_claim(
    name = "ml-gpu-claim",
    device_class = "gpu.nvidia.com",
    count = 1,
    device_tolerations = [
        {"key": "gpu.nvidia.com/mig", "operator": "Exists"}
    ],
)
k8s.apply(claim)

# 3. Attach claim to deployment and container
workload = k8s.obj.deployment(
    name = "llm-inference",
    replicas = 2,
    resource_claims = [{"name": "gpu", "claim_name": "ml-gpu-claim"}],
    containers = [
        k8s.obj.container(
            name = "engine",
            image = "vllm/vllm-openai:latest",
            claims = [{"name": "gpu"}],
        )
    ],
)
k8s.apply(workload)

# 4. Inspect claim allocation status
claims = k8s.claims(namespace="default")
for c in claims:
    print(c.metadata.name, c.status.get("allocation"))
```

### Example — Persistent Volumes and Workload Storage

Starkite supports typed constructors and ergonomic workload binding for Kubernetes storage primitives:

```python
# 1. Define cluster-level StorageClass
sc = k8s.obj.storage_class(
    name = "fast-ssd",
    provisioner = "kubernetes.io/no-provisioner",
    volume_binding_mode = "WaitForFirstConsumer",
    allow_volume_expansion = True,
)
k8s.apply(sc)

# 2. Define PersistentVolumeClaim
pvc = k8s.obj.persistent_volume_claim(
    name = "db-data",
    storage = "20Gi",
    storage_class_name = "fast-ssd",
    access_modes = ["ReadWriteOnce"],
)
k8s.apply(pvc, namespace="default")

# 3. Mount volume in a Deployment using object shortcut
workload = k8s.obj.deployment(
    name = "postgres",
    replicas = 1,
    volumes = [
        k8s.obj.volume(name="data", pvc=pvc),  # direct KubeResource reference
        k8s.obj.volume(name="scratch", empty_dir=True),  # bool shortcut
    ],
    containers = [
        k8s.obj.container(
            name = "db",
            image = "postgres:16",
            volume_mounts = [
                k8s.obj.volume_mount(name="data", mount_path="/var/lib/postgresql/data"),
                k8s.obj.volume_mount(name="scratch", mount_path="/tmp"),
            ],
        ),
    ],
)
k8s.apply(workload, namespace="default")

# 4. Inspect storage resources
pvcs = k8s.pvcs(namespace="default")
for p in pvcs:
    print(p.metadata.name, p.status.phase, p.spec.resources.requests.storage)
```

### Example — Hardened Pod Isolation and Resize Policy

Starkite supports User Namespaces (rootless isolation) and in-place container resize policies:

```python
# 1. Define hardened Pod with rootless User Namespaces and security context
pod = k8s.obj.pod(
    name = "secure-worker",
    host_users = False,  # Maps container root UID 0 to an unprivileged host UID (GA 1.36)
    security_context = k8s.obj.security_context(
        run_as_non_root = True,
        apparmor_profile = {"type": "RuntimeDefault"},
        seccomp_profile = {"type": "RuntimeDefault"},
    ),
    containers = [
        k8s.obj.container(
            name = "worker",
            image = "alpine:latest",
            command = ["sleep", "3600"],
            resize_policy = [
                {"resource_name": "cpu", "restart_policy": "NotRequired"},
                {"resource_name": "memory", "restart_policy": "NotRequired"},
            ],
        ),
    ],
)
k8s.apply(pod, namespace="default")

# 2. Resize the running container in-place without pod restarts
k8s.resize("secure-worker", container="worker", cpu="500m", memory="256Mi", namespace="default")
```

### Example — Gateway API Networking

Gateway API (`gateway.networking.k8s.io/v1`) models role-oriented traffic routing decoupling gateway infrastructure from route configurations:

```python
# 1. Define GatewayClass and Gateway
gc = k8s.obj.gateway_class(
    name = "cilium",
    controller_name = "io.cilium/gateway-controller",
    description = "Cilium GatewayClass",
)
k8s.apply(gc)

gw = k8s.obj.gateway(
    name = "prod-gw",
    gateway_class = gc,  # unwraps KubeResource name
    listeners = [
        {
            "name": "http",
            "port": 80,
            "protocol": "HTTP",
            "allowed_routes": {"namespaces": {"from": "Same"}},
        },
    ],
)
k8s.apply(gw, namespace="default")

# 2. Define HTTPRoute referencing Gateway
route = k8s.obj.http_route(
    name = "api-route",
    parent_refs = [gw],  # unwraps to {"name": "prod-gw"}
    hostnames = ["api.example.com"],
    rules = [
        {
            "matches": [{"path": {"type": "PathPrefix", "value": "/v1"}}],
            "backend_refs": [{"name": "api-service", "port": 8080}],
        },
    ],
)
k8s.apply(route, namespace="default")

# 3. High-level routing shortcut
k8s.route("web-route", gateway="prod-gw", service="web-service", port=80, prefix="/web", namespace="default")
```

### Example — In-Tree Admission Governance via CEL

ValidatingAdmissionPolicy (`admissionregistration.k8s.io/v1`) provides declarative admission evaluation inside the API server via CEL expressions:

```python
# 1. Define ValidatingAdmissionPolicy
vap = k8s.obj.validating_admission_policy(
    name = "disallow-privileged",
    match_constraints = {
        "resource_rules": [{
            "api_groups": [""],
            "api_versions": ["v1"],
            "resources": ["pods"],
            "operations": ["CREATE", "UPDATE"],
        }],
    },
    validations = [
        {
            "expression": "!object.spec.containers.exists(c, c.securityContext.?privileged.orValue(false))",
            "message": "Privileged containers are prohibited",
        },
    ],
)
k8s.apply(vap)

# 2. Bind policy with actions
binding = k8s.obj.validating_admission_policy_binding(
    name = "disallow-privileged-binding",
    policy_name = vap,  # unwraps to "disallow-privileged"
    validation_actions = ["Deny"],
)
k8s.apply(binding)

# 3. Pre-flight client-side evaluation prior to submission
pod = k8s.obj.pod(
    name = "insecure-pod",
    containers = [
        k8s.obj.container(
            name = "app",
            image = "alpine",
            security_context = k8s.obj.security_context(privileged=True),
        ),
    ],
)
res = k8s.validate(pod, policy=vap)
if not res.valid:
    print("Pre-flight validation failed:", res.violations)
```

### Utilities

| Function | Returns | Description |
|----------|---------|-------------|
| `k8s.yaml(manifest)` | `string` | Render a manifest dict or KubeResource as YAML |
| `k8s.config(context="", namespace="", kubeconfig="", timeout="", jump=None, server="", tls_server_name="")` | `k8s.client` | Create an explicit Kubernetes client bound to the specified context, kubeconfig, namespace, SSH bastion, or server override |

## k8s.client

Explicit cluster client returned by `k8s.config(...)`. Exposes every top-level cluster operation (`get`, `list`, `create`, `apply`, `delete`, `patch`, `label`, `annotate`, `status`, `event`, `events`, `watch`, `wait_for`, `deploy`, `run`, `expose`, `scale`, `autoscale`, `rollout`, etc.) plus client-scoped builders and namespaces:

| Member | Type | Description |
|--------|------|-------------|
| `k8s.client.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)` | `k8s.controller` | Create a composable controller bound to this client |
| `k8s.client.finalizer` | `k8s.finalizer` | Symmetric client-bound finalizer namespace (`has`, `add`, `remove`) |
| `k8s.client.condition` | `k8s.condition` | Symmetric client-bound condition namespace (`get`, `set`) |
| `k8s.client.server()` | `string` or `None` | Return configured API server URL |
| `k8s.client.tls_server_name()` | `string` or `None` | Return configured TLS SNI server name override |
| `k8s.client.fleet(kind="Pod", namespace="", labels={}, label_selector="", fields="", timeout="")` | `Fleet` | Build an execution fleet targeting nodes or pods from this client |
| `k8s.client.close()` | `None` | Close any active SSH bastion tunnel attached to this client |

## Examples

### Get and list resources

```python
# Get a specific pod
pod = k8s.get("pod", "web-abc123", namespace="default")
print(pod.status.phase)

# List pods by label
pods = k8s.list("pod", namespace="default", labels="app=web")
for p in pods:
    print(p.metadata.name, p.status.phase)
```

### Create from YAML

```python
manifest = yaml.decode(read_text("deployment.yaml"))
k8s.create(manifest, namespace="production")
```

### Apply a manifest

```python
k8s.apply({
    "apiVersion": "v1",
    "kind": "ConfigMap",
    "metadata": {"name": "app-config"},
    "data": {"key": "value"},
}, namespace="default")
```

### Deploy and expose

```python
result = k8s.deploy("web", "nginx:latest", replicas=3, port=80, namespace="default",
    labels={"app": "web", "tier": "frontend"},
    env={"ENV": "production"},
)
printf("Deployed: %s, Service: %s\n", result.deployment, result.service)

k8s.expose("deployment", "web", port=80, type="LoadBalancer", namespace="default")
```

### Scale and autoscale

```python
k8s.scale("deployment", "web", replicas=5, namespace="default")
k8s.autoscale("deployment", "web", min=2, max=10, cpu_percent=70, namespace="default")
```

### Rollout management

```python
# Restart a deployment
k8s.rollout("deployment", "web", action="restart", namespace="default")

# Check rollout status
status = k8s.rollout("deployment", "web", action="status", namespace="default")
printf("Complete: %s, Ready: %d/%d\n", status.complete, status.ready, status.replicas)

# Pause a rollout (e.g., during debugging)
k8s.rollout("deployment", "web", action="pause", namespace="default")
# Resume a paused rollout
k8s.rollout("deployment", "web", action="resume", namespace="default")
```

### Update container image

```python
k8s.set_image("deployment", "web", "nginx", "nginx:1.25", namespace="default")
```

### Set environment variables

```python
k8s.set_env("deployment", "web", {"LOG_LEVEL": "debug", "DB_HOST": "db-01"},
    namespace="default", container="web")
```

### Set resource limits

```python
k8s.set_resources("deployment", "web",
    requests={"cpu": "100m", "memory": "128Mi"},
    limits={"cpu": "500m", "memory": "512Mi"},
    namespace="default",
)
```

### Run a one-off job

```python
result = k8s.run("debug", "busybox", command=["sh", "-c", "nslookup kubernetes"],
    namespace="default", rm=True, timeout="1m")
```

### Delete and patch

```python
k8s.delete("pod", "web-abc123", namespace="default")

k8s.patch("deployment", "web", {"spec": {"replicas": 5}},
    namespace="default", type="merge")
```

### Labeling and annotating

```python
k8s.label("pod", "web-abc123", {"version": "v2", "canary": "true"}, namespace="default")
k8s.annotate("deployment", "web", {"deploy-note": "hotfix"}, namespace="default")
```

### Cloning base objects

Clone base `KubeResource` values with selective overrides and render the resulting manifests offline:

```python
base_cm = k8s.obj.config_map(name = "app-cfg", data = {"MODE": "dev", "LOG": "info"})
base_dep = k8s.obj.deployment(
    name = "web",
    replicas = 1,
    labels = {"app": "web"},
    containers = [{
        "name": "web",
        "image": "nginx:1.27",
        "env": [{"name": "MODE", "valueFrom": {"configMapKeyRef": {"name": "app-cfg", "key": "MODE"}}}],
    }],
)

prod_cm = k8s.obj.config_map(base_cm, data = {"MODE": "prod"})
prod_dep = k8s.obj.deployment(base_dep, replicas = 3, labels = {"environment": "production"})
print(k8s.yaml([prod_cm, prod_dep]))
```

### Server-Side Apply Diffing

Inspect drift between local manifests and live cluster state before applying:

```python
diff_report = k8s.diff(read_text("deployment.yaml"), namespace="production")
if diff_report.has_drift:
    print("Detected drift in fields:", diff_report.drifted_fields)
    print("Unified diff:\n", diff_report.diff)
if diff_report.conflicts:
    print("Field ownership conflicts:", diff_report.conflicts)
```

### Declarative Pruning

Apply a manifest set and automatically delete omitted resources previously managed by `field_manager`:

```python
# Apply current desired resources and prune stale resources labeled with app=my-stack
k8s.apply(
    [app_dep, app_svc],
    namespace = "production",
    prune = True,
    prune_labels = {"app": "my-stack"},
)
```

### Pod Eviction & Disruption Budgets

Evict a Pod via the `/eviction` subresource, honoring `PodDisruptionBudget` constraints:

```python
# Test eviction using dry_run without terminating the pod
result = k8s.evict("web-worker-0", namespace="production", dry_run=True)
print("Eviction permitted:", result.evicted)

# Real eviction
k8s.evict("web-worker-0", namespace="production")
```

### Cluster info

```python
ver = k8s.version()
print("Kubernetes:", ver.git_version)

resources = k8s.api_resources()
for r in resources:
    print(r.name, r.kind)
```

> **Note:**
All `k8s` functions that can fail support `try_` variants that return a `Result` instead of raising an error.
