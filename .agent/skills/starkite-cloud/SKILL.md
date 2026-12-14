---
name: starkite-cloud
description: >-
  Automate cloud operations, infrastructure lifecycles, and data workflows
  using Starkite. Use when authoring or debugging Starkite automation scripts
  targeting cloud modules (http, k8s, concur, sql, ssh, containers, fleet,
  inventory, retry).
---

# Starkite Cloud Operations Skill

This skill teaches autonomous agents how to author idiomatic, sandboxed, and robust Starkite automation scripts.

## Tier 1: Core Language Invariants & Execution Rules

Autonomous agents generating Starkite scripts MUST adhere to six core execution rules:

1. **Automatic Entrypoint Execution (`main()`)**:
   - Starkite scripts define entry logic inside `def main():` or `def main(ctx):`.
   - **NEVER** call `main()` at the top-level. The runtime automatically discovers and invokes `main()`.
   - Calling `main()` manually causes duplicate execution and corrupts exit status codes.

2. **Error Handling via `try_` Result Pattern**:
   - Built-in functions have safe `try_` variants (e.g. `fs.try_read_text`, `os.try_exec`, `http.try_get`).
   - Safe functions return a `Result` (or `ExecResult`) with status fields: `res.ok` (bool), `res.value` (any), and `res.error` / `res.err` (string).
   - **ALWAYS** check `res.ok` before reading `res.value`. If `res.ok` is False, handle `res.error` (or `res.err`) gracefully.
   - Direct functions (e.g. `fs.read_text`) raise uncatchable runtime failures on error.

3. **Kernel Sandbox Isolation Constraints**:
   - Scripts execute within OS-level sandboxes (Landlock LSM on Linux, Seatbelt on macOS, AppContainers on Windows).
   - By default, file writes and network access outside the script directory are restricted.
   - Always use `fs.path` for path normalization across operating systems (automatically converts `/` and `\`).
   - Scripts requiring network or write access must use appropriate CLI flags (`--sandbox-net-allow`, `--sandbox-path-write`).

4. **Auto-Loaded Standard Library Modules**:
   - Standard modules (`args`, `base64`, `concur`, `containers`, `csv`, `fleet`, `fmt`, `fs`, `gzip`, `hash`, `http`, `inventory`, `io`, `json`, `log`, `os`, `regexp`, `retry`, `runtime`, `sandbox`, `sql`, `ssh`, `strings`, `table`, `template`, `test`, `time`, `uuid`, `vars`, `yaml`, `zip`, plus `k8s` in cloud/default editions and `mcp` in AI/default editions) are predeclared globals.
   - **DO NOT** write `import fs` or `load("fs", ...)` for built-in modules.
   - Use `load("./path/to/script.star", "symbol")` (or `load("./local_mod", "symbol")`) for relative files and module directories, or `load("namespace/name", "symbol")` for installed modules.

5. **Starlark Native String Methods**:
   - Strings in Starlark are native objects with built-in methods: `s.split(sep)`, `s.startswith(pfx)`, `s.endswith(sfx)`, `s.strip()`, `s.replace(old, new)`, and `sep.join(list)`.
   - **DO NOT** call `strings.split()` or `strings.has_prefix()`. The `strings` module provides only specialized non-builtin helpers (`center`, `cut`, `equal`, `has_any`, `ljust`, `quote`, `rjust`, `unquote`).

6. **Container Conventions (`struct`, `dict`, `AttrDict`)**:
   - Use `struct(...)` for fixed-schema records, typed configuration, helper return values, and loaded module exports (dot access `cfg.port`, immutable).
   - Use `dict` (`{...}`) for dynamic key-value maps, HTTP headers, environment maps, label maps, and keyed lookups.
   - Built-in dynamic inspection calls (`k8s.get`, `k8s.list`, `containers.inspect`) return `AttrDict` for dot-access over arbitrary schemas.

## Tier 2: Scripting Idioms & Production Recipes

### Concurrent Fan-Out & Rate-Limited Pipelines
```python
def check_endpoint(target):
    res = http.try_get("https://" + target + "/healthz")
    return struct(target = target, alive = res.ok and res.value.status_code == 200)

def main():
    endpoints = ["node1.internal", "node2.internal", "node3.internal"]
    # Concurrently check endpoints with worker pool limit of 2
    results = concur.map(endpoints, check_endpoint, workers=2)
    for r in results:
        log.info("Endpoint %s alive=%s" % (r.target, r.alive))
```

### Kubernetes Cluster Triage & Resource Inspection
```python
def main():
    pods_res = k8s.try_list("pods", namespace="default")
    if pods_res.ok:
        for pod in pods_res.value:
            phase = pod.status.phase
            if phase != "Running":
                log.warn("Pod %s is in state: %s" % (pod.metadata.name, phase))
    else:
        log.error("Failed to query cluster: %s" % pods_res.error)
```

## Tier 3: Complete Module & Member Reference Tables

Reference documentation for all functions, methods, and return types within this skill's scope.

### Module `concur`

concur provides concurrent execution: map, each, exec

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `each` | `concur.each(items, func, workers=0, timeout="", on_error="abort")` | `None` | Apply `func` to each item concurrently (no return values) | `concur.try_each` |
| `exec` | `concur.exec(*fns, timeout="", on_error="abort")` | `tuple` | Execute multiple functions concurrently, returning their results | `concur.try_exec` |
| `map` | `concur.map(items, func, workers=0, timeout="", on_error="abort")` | `list` | Apply `func` to each item concurrently, returning results in order | `concur.try_map` |

### Module `containers`

containers provides container engine management: config() returns a client for daemon operations

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `config` | `containers.config(host=None, timeout="30s")` | `containers.client` | Create an explicit container engine client targeting the discovered or configured daemon socket | `containers.try_config` |
| `delete` | `containers.delete(target, force=False, volumes=False)` | `None` | Remove a container (alias for `containers.remove`) | `containers.try_delete` |
| `exec` | `containers.exec(target, command, env=None, user=None, workdir=None)` | `containers.exec_result` | Run a command inside a running container on the default engine | `containers.try_exec` |
| `image_build` | `containers.image_build(path, tag=None, dockerfile="Dockerfile")` | `string` | Build an image from a build context directory and return build logs | `containers.try_image_build` |
| `image_inspect` | `containers.image_inspect(image)` | `AttrDict` | Return raw engine inspection metadata for an image | `containers.try_image_inspect` |
| `image_list` | `containers.image_list(all=False)` | `list[struct]` | List images stored in the engine | `containers.try_image_list` |
| `image_pull` | `containers.image_pull(image, auth=None)` | `None` | Pull an image reference from a registry | `containers.try_image_pull` |
| `image_remove` | `containers.image_remove(image, force=False)` | `None` | Remove an image from local storage | `containers.try_image_remove` |
| `inspect` | `containers.inspect(target)` | `AttrDict` | Return raw engine inspection metadata for a container | `containers.try_inspect` |
| `list` | `containers.list(all=False)` | `list[AttrDict]` | List running containers, or all containers when `all=True` | `containers.try_list` |
| `remove` | `containers.remove(target, force=False, volumes=False)` | `None` | Remove a container and optionally its anonymous volumes | `containers.try_remove` |
| `run` | `containers.run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create and start a container on the default engine | `containers.try_run` |
| `stop` | `containers.stop(target, timeout=10)` | `None` | Stop a running container | `containers.try_stop` |

#### Exported Type `containers.client` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `create` | `containers.client.create(image, name="", command=None, ports=None, volumes=None, env=None, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create a stopped container without starting it |
| `delete` | `containers.client.delete(target, force=False, volumes=False)` | `None` | Remove a container (alias for `remove`) |
| `endpoint` | `containers.client.endpoint` | `string` | Normalized engine endpoint URL |
| `exec` | `containers.client.exec(target, command, env=None, user=None, workdir=None)` | `containers.exec_result` | Execute a command inside a container |
| `get` | `containers.client.get(id)` | `AttrDict` | Fetch summary container attributes (`id`, `name`, `image`, `status`, `ports`) |
| `image_build` | `containers.client.image_build(path, tag=None, dockerfile="Dockerfile")` | `string` | Build an image from a local context directory and return logs |
| `image_inspect` | `containers.client.image_inspect(image)` | `AttrDict` | Return raw engine inspect payload for an image |
| `image_list` | `containers.client.image_list(all=False)` | `list[struct]` | List images as structs (`id`, `size`, `created`, `repo_tags`, `repo_digests`, `labels`) |
| `image_pull` | `containers.client.image_pull(image, auth=None)` | `None` | Pull an image reference with optional base64 or dict/struct `auth` |
| `image_remove` | `containers.client.image_remove(image, force=False)` | `None` | Remove an image |
| `inspect` | `containers.client.inspect(target)` | `AttrDict` | Return full engine inspect payload for a container |
| `list` | `containers.client.list(all=False)` | `list[AttrDict]` | List containers |
| `logs` | `containers.client.logs(target, follow=False, tail="all", stdout=True, stderr=True)` | `io.reader` | Open a streaming reader over container logs |
| `ping` | `containers.client.ping()` | `bool` | Ping the container engine daemon |
| `port` | `containers.client.port(target, port)` | `int` | Resolve the bound host port mapped to container `port` |
| `prune` | `containers.client.prune(containers=True, volumes=False, images=False)` | `struct` | Reclaim unused containers, volumes, and images (`containers_deleted`, `volumes_deleted`, `images_deleted`, `space_reclaimed`) |
| `remove` | `containers.client.remove(target, force=False, volumes=False)` | `None` | Remove a container |
| `restart` | `containers.client.restart(target, timeout=10)` | `None` | Restart a container |
| `run` | `containers.client.run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create and start a container |
| `socket` | `containers.client.socket` | `string` | Raw daemon socket address bound to the client |
| `start` | `containers.client.start(target)` | `None` | Start a created or stopped container |
| `stop` | `containers.client.stop(target, timeout=10)` | `None` | Gracefully stop a running container |
| `try_create` | `containers.client.try_create(image, name="", command=None, ports=None, volumes=None, env=None, network=None, cpu=None, memory=None, auto_remove=False)` | `Result` | Create a stopped container without starting it Returns a Result instead of raising. |
| `try_delete` | `containers.client.try_delete(target, force=False, volumes=False)` | `Result` | Remove a container (alias for `remove`) Returns a Result instead of raising. |
| `try_exec` | `containers.client.try_exec(target, command, env=None, user=None, workdir=None)` | `Result` | Execute a command inside a container Returns a Result instead of raising. |
| `try_get` | `containers.client.try_get(id)` | `Result` | Fetch summary container attributes (`id`, `name`, `image`, `status`, `ports`) Returns a Result instead of raising. |
| `try_image_build` | `containers.client.try_image_build(path, tag=None, dockerfile="Dockerfile")` | `Result` | Build an image from a local context directory and return logs Returns a Result instead of raising. |
| `try_image_inspect` | `containers.client.try_image_inspect(image)` | `Result` | Return raw engine inspect payload for an image Returns a Result instead of raising. |
| `try_image_list` | `containers.client.try_image_list(all=False)` | `Result` | List images as structs (`id`, `size`, `created`, `repo_tags`, `repo_digests`, `labels`) Returns a Result instead of raising. |
| `try_image_pull` | `containers.client.try_image_pull(image, auth=None)` | `Result` | Pull an image reference with optional base64 or dict/struct `auth` Returns a Result instead of raising. |
| `try_image_remove` | `containers.client.try_image_remove(image, force=False)` | `Result` | Remove an image Returns a Result instead of raising. |
| `try_inspect` | `containers.client.try_inspect(target)` | `Result` | Return full engine inspect payload for a container Returns a Result instead of raising. |
| `try_list` | `containers.client.try_list(all=False)` | `Result` | List containers Returns a Result instead of raising. |
| `try_logs` | `containers.client.try_logs(target, follow=False, tail="all", stdout=True, stderr=True)` | `Result` | Open a streaming reader over container logs Returns a Result instead of raising. |
| `try_ping` | `containers.client.try_ping()` | `Result` | Ping the container engine daemon Returns a Result instead of raising. |
| `try_port` | `containers.client.try_port(target, port)` | `Result` | Resolve the bound host port mapped to container `port` Returns a Result instead of raising. |
| `try_prune` | `containers.client.try_prune(containers=True, volumes=False, images=False)` | `Result` | Reclaim unused containers, volumes, and images (`containers_deleted`, `volumes_deleted`, `images_deleted`, `space_reclaimed`) Returns a Result instead of raising. |
| `try_remove` | `containers.client.try_remove(target, force=False, volumes=False)` | `Result` | Remove a container Returns a Result instead of raising. |
| `try_restart` | `containers.client.try_restart(target, timeout=10)` | `Result` | Restart a container Returns a Result instead of raising. |
| `try_run` | `containers.client.try_run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False)` | `Result` | Create and start a container Returns a Result instead of raising. |
| `try_start` | `containers.client.try_start(target)` | `Result` | Start a created or stopped container Returns a Result instead of raising. |
| `try_stop` | `containers.client.try_stop(target, timeout=10)` | `Result` | Gracefully stop a running container Returns a Result instead of raising. |
| `try_version` | `containers.client.try_version()` | `Result` | Query engine version and API metadata Returns a Result instead of raising. |
| `try_wait` | `containers.client.try_wait(target, condition="not-running")` | `Result` | Block until a container reaches `condition` and return exit status code Returns a Result instead of raising. |
| `version` | `containers.client.version()` | `dict` | Query engine version and API metadata |
| `wait` | `containers.client.wait(target, condition="not-running")` | `int` | Block until a container reaches `condition` and return exit status code |

#### Exported Type `containers.exec_result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `exit_code` | `containers.exec_result.exit_code` | `int` | Process exit code (`0` on success) |
| `ok` | `containers.exec_result.ok` | `bool` | `True` when `exit_code == 0` |
| `stderr` | `containers.exec_result.stderr` | `string` | Captured standard error |
| `stdout` | `containers.exec_result.stdout` | `string` | Captured standard output |

### Module `fleet`

fleet provides compute resource fleet management: new, file, hosts_file

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `file` | `fleet.file(path)` | `Fleet` | Load a fleet from a static YAML or JSON file. Alias for `fleet.new(file=path)`. | `fleet.try_file` |
| `host_file` | `fleet.host_file(path="/etc/hosts", loopback=False)` | `Fleet` | Alias for `fleet.hosts_file()`. | `fleet.try_host_file` |
| `hosts_file` | `fleet.hosts_file(path="/etc/hosts", loopback=False)` | `Fleet` | Ingest compute resources from a standard POSIX hosts file. | `fleet.try_hosts_file` |
| `new` | `fleet.new(**kwargs \| source)` | `Fleet` | Canonical factory constructor. Constructs a fleet from a file, hosts file, list, function, or JSON string. | `fleet.try_new` |

#### Exported Type `fleet.fleet` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `addresses` | `f.addresses(key="address")` | `list[string]` | Extract a list of network IP addresses or hostnames. |
| `count` | `f.count` | `int` | Number of compute resources in the fleet. |
| `filter` | `f.filter(predicate_fn)` | `Fleet` | Return a filtered subset where `predicate_fn(item)` is truthy. |
| `first` | `f.first()` | `dict or None` | The first resource dictionary, or `None` if the fleet is empty. |
| `group_by` | `f.group_by(key)` | `dict[string, Fleet]` | Group resources by attribute into a dictionary of sub-fleets. |
| `ids` | `f.ids()` | `list[string]` | Extract a list of resource IDs. |
| `items` | `f.items` | `list[dict]` | All resources as Starlark dictionaries. |
| `names` | `f.names()` | `list[string]` | Extract a list of resource names. |

### Module `http`

http provides HTTP client and server: get, post, put, patch, delete, url, config, server, serve

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `config` | `http.config(timeout="30s", headers={})` | `None` | Set default client configuration | `http.try_config` |
| `delete` | `http.delete(url, headers={}, timeout="")` | `http.response` | Send DELETE request directly to a URL | `http.try_delete` |
| `get` | `http.get(url, headers={}, timeout="")` | `http.response` | Send GET request directly to a URL | `http.try_get` |
| `patch` | `http.patch(url, body=None, headers={}, timeout="")` | `http.response` | Send PATCH request directly to a URL | `http.try_patch` |
| `post` | `http.post(url, body=None, headers={}, timeout="")` | `http.response` | Send POST request directly to a URL | `http.try_post` |
| `put` | `http.put(url, body=None, headers={}, timeout="")` | `http.response` | Send PUT request directly to a URL | `http.try_put` |
| `serve` | `http.serve(handler_or_routes, port=0, host="", tls_cert="", tls_key="")` | `None` | Quick-start a server with a handler or route dict | `http.try_serve` |
| `server` | `http.server(port=0, host="", tls_cert="", tls_key="", read_timeout="", write_timeout="", idle_timeout="", shutdown_timeout="", max_header_bytes=0, max_body_bytes=0)` | `http.server` | Create an HTTP server. Timeout kwargs take duration strings (e.g. `"30s"`); `max_*_bytes` take integer byte sizes | `http.try_server` |
| `url` | `http.url(url_string)` | `http.url` | Create a URL object for making requests | `http.try_url` |

#### Exported Type `http.request` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `body` | `body` | `string` | Request body |
| `headers` | `headers` | `dict` | Response headers |
| `host` | `host` | `string` | Request host |
| `method` | `method` | `string` | HTTP method (`"GET"`, `"POST"`, etc.) |
| `params` | `params` | `dict` | URL path parameters |
| `path` | `path` | `string` | Request path |
| `query` | `query` | `dict` | Query string parameters |
| `remote_addr` | `remote_addr` | `string` | Client remote address |
| `url` | `url` | `string` | Full request URL |

#### Exported Type `http.response` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `body` | `body` | `string` | Request body |
| `get_bytes` | `resp.get_bytes()` | `bytes` | Get response body as bytes |
| `get_reader` | `resp.get_reader()` | `io.reader` | Open active response body for streaming reads |
| `get_text` | `resp.get_text()` | `string` | Get response body as text |
| `headers` | `headers` | `dict` | Response headers |
| `status` | `status` | `string` | Status text (e.g. `"200 OK"`) |
| `status_code` | `status_code` | `int` | HTTP status code (e.g. `200`) |
| `try_get_bytes` | `resp.try_get_bytes()` | `Result` | Get response body as bytes Returns a Result instead of raising. |
| `try_get_reader` | `resp.try_get_reader()` | `Result` | Open active response body for streaming reads Returns a Result instead of raising. |
| `try_get_text` | `resp.try_get_text()` | `Result` | Get response body as text Returns a Result instead of raising. |

#### Exported Type `http.server` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `handle` | `srv.handle(pattern, handler)` | `None` | Register a route handler |
| `port` | `srv.port()` | `int` | Get the port the server is listening on |
| `serve` | `srv.serve(port=0, host="", tls_cert="", tls_key="")` | `None` | Start server and block |
| `shutdown` | `srv.shutdown()` | `None` | Gracefully shut down the server |
| `start` | `srv.start(port=0, host="", tls_cert="", tls_key="")` | `None` | Start server in background |
| `try_handle` | `srv.try_handle(pattern, handler)` | `Result` | Register a route handler Returns a Result instead of raising. |
| `try_port` | `srv.try_port()` | `Result` | Get the port the server is listening on Returns a Result instead of raising. |
| `try_serve` | `srv.try_serve(port=0, host="", tls_cert="", tls_key="")` | `Result` | Start server and block Returns a Result instead of raising. |
| `try_shutdown` | `srv.try_shutdown()` | `Result` | Gracefully shut down the server Returns a Result instead of raising. |
| `try_start` | `srv.try_start(port=0, host="", tls_cert="", tls_key="")` | `Result` | Start server in background Returns a Result instead of raising. |
| `try_use` | `srv.try_use(middleware)` | `Result` | Add middleware function Returns a Result instead of raising. |
| `use` | `srv.use(middleware)` | `None` | Add middleware function |

#### Exported Type `http.url` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `delete` | `url.delete(headers={}, timeout="")` | `http.response` | Send DELETE request |
| `get` | `url.get(headers={}, timeout="")` | `http.response` | Send GET request |
| `patch` | `url.patch(body, headers={}, timeout="")` | `http.response` | Send PATCH request |
| `post` | `url.post(body, headers={}, timeout="")` | `http.response` | Send POST request |
| `put` | `url.put(body, headers={}, timeout="")` | `http.response` | Send PUT request |
| `try_delete` | `url.try_delete(headers={}, timeout="")` | `Result` | Send DELETE request Returns a Result instead of raising. |
| `try_get` | `url.try_get(headers={}, timeout="")` | `Result` | Send GET request Returns a Result instead of raising. |
| `try_patch` | `url.try_patch(body, headers={}, timeout="")` | `Result` | Send PATCH request Returns a Result instead of raising. |
| `try_post` | `url.try_post(body, headers={}, timeout="")` | `Result` | Send POST request Returns a Result instead of raising. |
| `try_put` | `url.try_put(body, headers={}, timeout="")` | `Result` | Send PUT request Returns a Result instead of raising. |

### Module `inventory`

inventory provides resource discovery: file, list, filter, group_by, merge, addresses

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `addresses` | `inventory.addresses(inventory, key="address")` | `list` | Extract a list of addresses from inventory items | `inventory.try_addresses` |
| `file` | `inventory.file(path)` | `InventoryValue` | Load an inventory from a YAML or JSON file | `inventory.try_file` |
| `filter` | `inventory.filter(inventory, filter_fn=None, **kwargs)` | `InventoryValue` | Filter items by a positional predicate function or keyword matches | `inventory.try_filter` |
| `group_by` | `inventory.group_by(inventory, key)` | `dict` | Group items by a key, returning `{value: InventoryValue}` | `inventory.try_group_by` |
| `list` | `inventory.list(inventory)` | `list[dict]` | Return all items as a list of dictionaries | `inventory.try_list` |
| `merge` | `inventory.merge(*inventories)` | `InventoryValue` | Merge multiple inventories into one | `inventory.try_merge` |

#### Exported Type `inventory.inventory` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `count` | `count` | `int` | Number of items in the inventory |
| `items` | `items` | `list[dict]` | The underlying list of items |

### Module `k8s`

k8s provides 3-tier Kubernetes operations: CRUD (get, list, apply, delete, patch, label, annotate), watch (watch, wait_for), I/O (logs, exec, port_forward), high-level (deploy, scale, rollout, drain), and k8s.obj constructors

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `annotate` | `k8s.annotate(kind, name, annotations, namespace="", timeout="")` | `AttrDict` | Set annotations on a resource (pass `None` as a key value to delete it) | `k8s.try_annotate` |
| `api_resources` | `k8s.api_resources()` | `list[struct]` | Available API resources (`name`, `kind`, `group_version`, `namespaced`, `verbs`) | `k8s.try_api_resources` |
| `apply` | `k8s.apply(manifest, namespace="", owner=None, field_manager="starkite", dry_run=False, force=False, prune=False, prune_labels={}, timeout="")` | `AttrDict or list[AttrDict]` | Apply resource(s) (server-side apply). Pass `owner` to inject `ownerReferences`; when `prune=True`, prunes omitted resources managed by `field_manager` matching `prune_labels` | `k8s.try_apply` |
| `autoscale` | `k8s.autoscale(kind, name, min=1, max=10, cpu_percent=80, namespace="", timeout="")` | `AttrDict` | Create a HorizontalPodAutoscaler | `k8s.try_autoscale` |
| `can_i` | `k8s.can_i(verb, resource, name="", namespace="", subresource="", group="", user="", groups=None, timeout="")` | `struct` | Check RBAC authorization via `SelfSubjectAccessReview` or impersonated `SubjectAccessReview` (`allowed`, `denied`, `reason`, `evaluation_error`) | `k8s.try_can_i` |
| `certificate_approve` | `k8s.certificate_approve(name, message="", reason="", timeout="")` | `struct` | Approve a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) | `k8s.try_certificate_approve` |
| `certificate_deny` | `k8s.certificate_deny(name, message="", reason="", timeout="")` | `struct` | Deny a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) | `k8s.try_certificate_deny` |
| `claims` | `k8s.claims(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `resource.k8s.io/v1` `ResourceClaim` objects for Dynamic Resource Allocation (DRA) | `k8s.try_claims` |
| `condition` | `k8s.condition()` | `None` | - | - |
| `config` | `k8s.config(context="", namespace="", kubeconfig="", timeout="", jump=None, server="", tls_server_name="")` | `k8s.client` | Create an explicit Kubernetes client bound to the specified context, kubeconfig, namespace, SSH bastion, or server override | `k8s.try_config` |
| `context` | `k8s.context()` | `string` | Current kubeconfig context name | `k8s.try_context` |
| `contexts` | `k8s.contexts(kubeconfig="")` | `struct` | List available kubeconfig contexts offline without cluster calls (`current`, `contexts` list of `name`, `cluster`, `user`, `namespace`, `current`; requires `fs.read`) | `k8s.try_contexts` |
| `controller` | `k8s.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)` | `k8s.controller` | Create a composable Kubernetes controller for the given resource kind | `k8s.try_controller` |
| `cordon` | `k8s.cordon(node, dry_run=False, timeout="")` | `AttrDict` | Mark a node unschedulable | `k8s.try_cordon` |
| `cp` | `k8s.cp(pod, src, dst, namespace="", container="", timeout="")` | `struct` | Copy single files or directories to/from a pod over WebSocket/SPDY fallback (`files`, `bytes`, `direction`, `dry_run`, `source`). Windows drive paths (`C:\...`) and `\\` UNC paths stay local | `k8s.try_cp` |
| `create` | `k8s.create(manifest, namespace="", dry_run=False, timeout="")` | `AttrDict or list[AttrDict]` | Create resource(s) from a manifest (single `AttrDict`, or `list[AttrDict]` for list or multi-doc YAML) | `k8s.try_create` |
| `create_token` | `k8s.create_token(service_account, namespace="", duration="1h", audiences=None, bound_pod="", bound_pod_uid="", timeout="")` | `struct` | Mint a bound ServiceAccount token via `TokenRequest` (`token`, `expiration_timestamp`, `service_account`, `namespace`; requires `k8s.admin`) | `k8s.try_create_token` |
| `debug_node` | `k8s.debug_node(node, image="ubuntu", command=None, namespace="default", timeout="3m")` | `struct` | Run a privileged host-debugging pod mounting `/` at `/host` on a node with guaranteed cleanup (`stdout`, `stderr`, `code`, `pod`, `node`, `namespace`, `cleaned_up`). Requires `--sandbox-call-allow=k8s.admin` (or unconfined) | `k8s.try_debug_node` |
| `debug_pod` | `k8s.debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, copy_to="", share_processes=False, cleanup=None, namespace="", timeout="3m")` | `struct` | Attach an ephemeral container or clone the pod (`copy_to` with optional `share_processes`) for zero-shell diagnostics (`stdout`, `stderr`, `code`, `container`, `pod`, `copied_from`, `cleaned_up`). `cleanup` defaults to `True` when `command` is set and `False` otherwise | `k8s.try_debug_pod` |
| `delete` | `k8s.delete(kind, name="", namespace="", labels="", ignore_not_found=False, wait=False, propagation="Background", dry_run=False, timeout="")` | `struct` | Delete resources by name or label selector with optional 404 suppression and termination wait (`deleted`, `count`, `not_found`) | `k8s.try_delete` |
| `deploy` | `k8s.deploy(name, image, replicas=1, port=0, namespace="", labels=None, env=None, timeout="")` | `struct` | Create a Deployment (`deployment`, `service`) | `k8s.try_deploy` |
| `describe` | `k8s.describe(kind, name, namespace="", timeout="")` | `struct` | Return detailed description of a resource (`resource` `AttrDict`, `conditions` `list[AttrDict]`, `events` `list[struct]`) | `k8s.try_describe` |
| `diff` | `k8s.diff(manifest, namespace="", field_manager="starkite", timeout="")` | `struct or list[struct]` | Server-side apply dry-run diff against live cluster state (`name`, `kind`, `namespace`, `has_drift`, `drifted_fields`, `conflicts`, `diff`, `live`, `merged`) | `k8s.try_diff` |
| `drain` | `k8s.drain(node, force=False, ignore_daemonsets=False, delete_emptydir_data=False, grace_period=-1, dry_run=False, timeout="3m")` | `struct` | Drain a node by evicting evictable pods via `/eviction` subresources with PDB retry handling (`node`, `evicted`, `errors`) | `k8s.try_drain` |
| `event` | `k8s.event(obj, reason, message, type="Normal", namespace="")` | `AttrDict` | Emit a Kubernetes event attached to `obj`. `type` can be `"Normal"` or `"Warning"` | `k8s.try_event` |
| `events` | `k8s.events(target=None, kind="", name="", namespace="", all_namespaces=False, type="", reason="", since="", limit=0, labels="", fields="", timeout="")` | `list[struct]` | Query diagnostic event streams with dual-API normalization (`events.k8s.io/v1` and `core/v1`). Also accepts `obj` alias and positional `events(obj)` or `events(kind, name)` forms; returns immutable event `struct`s (`.regarding` `struct`, `.raw` `AttrDict`) sorted newest first | `k8s.try_events` |
| `evict` | `k8s.evict(name, namespace="", grace_period=-1, dry_run=False, timeout="")` | `struct` | Evict a Pod via `/eviction` subresource, honoring `PodDisruptionBudgets` (`evicted`, `name`, `namespace`, `dry_run`) | `k8s.try_evict` |
| `exec` | `k8s.exec(name, command, namespace="", container="", stdin="", timeout="")` | `struct` | Run a command in a pod with optional `stdin` over KEP-4006 WebSocket with SPDY fallback (`stdout`, `stderr`, `code`) | `k8s.try_exec` |
| `explain` | `k8s.explain(kind, field="", recursive=False, timeout="")` | `struct` | Inspect OpenAPI v3 schema docs for a kind or dotted field path (`kind`, `group`, `version`, `field`, `type`, `description`, `required`, `fields`) | `k8s.try_explain` |
| `expose` | `k8s.expose(kind, name, port, target_port=0, type="ClusterIP", namespace="", timeout="")` | `AttrDict` | Expose a resource as a Service | `k8s.try_expose` |
| `finalizer` | `k8s.finalizer()` | `None` | - | - |
| `get` | `k8s.get(kind, name, namespace="", timeout="")` | `AttrDict` | Get a single resource | `k8s.try_get` |
| `is_deleting` | `k8s.is_deleting(obj)` | `bool` | Check if `obj.metadata.deletionTimestamp` is set | `k8s.try_is_deleting` |
| `label` | `k8s.label(kind, name, labels, namespace="", timeout="")` | `AttrDict` | Set labels on a resource (pass `None` as a key value to delete it) | `k8s.try_label` |
| `list` | `k8s.list(kind, namespace="", all_namespaces=False, labels="", fields="", timeout="")` | `list[AttrDict]` | List resources in a namespace or across all namespaces with optional label/field selectors | `k8s.try_list` |
| `logs` | `k8s.logs(name="", kind="", selector="", namespace="", container="", all_containers=False, tail=0, limit_bytes=10485760, since="", previous=False, timeout="")` | `string or dict` | Fetch logs from a pod, `kind/name` workload/service target, or label `selector`. Returns `string` for a single pod, or `dict` (`{pod: log}` / `{container: log}` / `{pod: {container: log}}`) for multi-pod or `all_containers=True` | `k8s.try_logs` |
| `logs_follow` | `k8s.logs_follow(name, handler=, namespace="", container="", tail=0, timeout="")` | `int` | Stream logs, calling required keyword `handler(line)` per line (returning `False` stops early), returning delivered line count | `k8s.try_logs_follow` |
| `namespace_name` | `k8s.namespace_name()` | `string` | Default namespace for the current context | `k8s.try_namespace_name` |
| `obj` | `k8s.obj()` | `None` | - | - |
| `patch` | `k8s.patch(kind, name, patch, namespace="", type="merge", dry_run=False, timeout="")` | `AttrDict` | Patch a resource. `type`: `"merge"`, `"strategic"`, or `"json"` | `k8s.try_patch` |
| `port_forward` | `k8s.port_forward(name, port, local_port=0, namespace="", kind="")` | `k8s.port_forward` | Forward a local port to a pod, `svc/`, `deploy/`, or `statefulset/` Ready pod port (resolving Service `targetPort`) over WebSocket/SPDY fallback | `k8s.try_port_forward` |
| `pvcs` | `k8s.pvcs(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `PersistentVolumeClaim` objects | `k8s.try_pvcs` |
| `pvs` | `k8s.pvs(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `PersistentVolume` objects | `k8s.try_pvs` |
| `resize` | `k8s.resize(name, container, cpu="", memory="", requests=None, limits=None, namespace="", timeout="30s")` | `AttrDict` | Resize CPU and memory allocations of a running container in-place without pod restart | `k8s.try_resize` |
| `rollout` | `k8s.rollout(kind, name, action="status", namespace="", revision=0, wait=False, timeout="")` | `struct, list[struct], or AttrDict` | Manage rollouts. `"status"` returns `struct(replicas, ready, updated, available, generation, observed_generation, complete)`; `"history"` returns `list[struct(revision, creation_timestamp, images, change_cause, current)]`; `"restart"`, `"pause"`, `"resume"`, `"undo"` return updated `AttrDict` (with optional `wait=True`) | `k8s.try_rollout` |
| `route` | `k8s.route(name, gateway=, service=, port=, prefix="/", host="", namespace="", timeout="")` | `struct` | Create or update an HTTPRoute binding a Gateway (`string`, `KubeResource`, or `AttrDict`) to a Service backend (`route`, `gateway`, `service`, `port`, `prefix`, `namespace`) | `k8s.try_route` |
| `run` | `k8s.run(name, image, command=None, namespace="", restart="Never", rm=False, timeout="3m")` | `struct` | Run a one-off Pod (`name`, `logs`) | `k8s.try_run` |
| `scale` | `k8s.scale(kind, name, replicas, namespace="", timeout="")` | `AttrDict` | Scale a resource to the given replica count | `k8s.try_scale` |
| `set_env` | `k8s.set_env(kind, name, env, namespace="", container="", timeout="")` | `AttrDict` | Set environment variables on a resource | `k8s.try_set_env` |
| `set_image` | `k8s.set_image(kind, name, container, image, namespace="", timeout="")` | `AttrDict` | Update the container image of a resource | `k8s.try_set_image` |
| `set_resources` | `k8s.set_resources(kind, name, requests=None, limits=None, namespace="", container="", timeout="")` | `AttrDict` | Set resource requests and limits | `k8s.try_set_resources` |
| `status` | `k8s.status(obj, status, namespace="", timeout="")` | `AttrDict` | Update the status subresource of a resource. Pass the resource as `obj` and the new status dict as `status` | `k8s.try_status` |
| `storage_classes` | `k8s.storage_classes(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `StorageClass` objects | `k8s.try_storage_classes` |
| `taint` | `k8s.taint(node, key, value="", effect="NoSchedule", dry_run=False, timeout="")` | `AttrDict` | Add a taint to a node. `effect`: `"NoSchedule"`, `"PreferNoSchedule"`, or `"NoExecute"` | `k8s.try_taint` |
| `top_nodes` | `k8s.top_nodes(sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage (`cpu_usage`, `memory_usage`, `cpu_percent`, `memory_percent`, `metrics_available`) plus `capacity` and `allocatable` (`AttrDict`) per node | `k8s.try_top_nodes` |
| `top_pods` | `k8s.top_pods(namespace="", all_namespaces=False, labels="", containers=False, sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage and summed requests per pod (`name`, `namespace`, `status`, `cpu_usage`, `memory_usage`, `cpu_request`, `memory_request`, `metrics_available`, `containers`) | `k8s.try_top_pods` |
| `triage` | `k8s.triage(kind, name="", namespace="", timeout="")` | `struct` | Diagnose workload or pod failures including scheduling, OOMKilled, crash loops, image pull errors, mount errors, and probe failures with guidance (`is_healthy`, `kind`, `name`, `namespace`, `primary_reason`, `exit_code`, `restart_count`, `failed_probe`, `previous_logs`, `events`, `guidance`) | `k8s.try_triage` |
| `uncordon` | `k8s.uncordon(node, dry_run=False, timeout="")` | `AttrDict` | Re-enable scheduling on a node | `k8s.try_uncordon` |
| `untaint` | `k8s.untaint(node, key, dry_run=False, timeout="")` | `AttrDict` | Remove a taint from a node by key | `k8s.try_untaint` |
| `validate` | `k8s.validate(manifest, policy=None, expression="", strict=False)` | `struct` | Evaluate CEL validation policies or expressions against a manifest client-side prior to cluster submission (`valid`, `message`, `violations`) | `k8s.try_validate` |
| `version` | `k8s.version()` | `struct` | Kubernetes server version info (`major`, `minor`, `git_version`, `platform`) | `k8s.try_version` |
| `wait_for` | `k8s.wait_for(kind, name="", condition="ready", status="True", namespace="", labels="", predicate=None, timeout="3m")` | `struct` | Block until named or selector-matched resource(s) reach `condition == status` or satisfy custom `predicate(obj)` (`ready`, `resource`, `resources`, `message`) | `k8s.try_wait_for` |
| `watch` | `k8s.watch(kind, namespace="", all_namespaces=False, labels="", timeout="", handler=None)` | `list[struct] or int` | Watch a resource kind across one or all namespaces. If `handler` is supplied, call `handler(event_type, obj)` per event and return event count; otherwise collect `struct(type, object)` items (`object` is `AttrDict`) | `k8s.try_watch` |
| `webhook` | `k8s.webhook(tls_cert=, tls_key=, port=9443, host="")` | `k8s.webhook` | Create a multi-route TLS admission webhook server | `k8s.try_webhook` |
| `whoami` | `k8s.whoami(timeout="")` | `struct` | Inspect current authenticated identity via `SelfSubjectReview` (`username`, `uid`, `groups`, `extra`) | `k8s.try_whoami` |
| `yaml` | `k8s.yaml(manifest)` | `string` | Render a manifest dict or KubeResource as YAML | `k8s.try_yaml` |

#### Exported Type `k8s.client` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `annotate` | `k8s.annotate(kind, name, annotations, namespace="", timeout="")` | `AttrDict` | Set annotations on a resource (pass `None` as a key value to delete it) |
| `api_resources` | `k8s.api_resources()` | `list[struct]` | Available API resources (`name`, `kind`, `group_version`, `namespaced`, `verbs`) |
| `apply` | `k8s.apply(manifest, namespace="", owner=None, field_manager="starkite", dry_run=False, force=False, prune=False, prune_labels={}, timeout="")` | `AttrDict or list[AttrDict]` | Apply resource(s) (server-side apply). Pass `owner` to inject `ownerReferences`; when `prune=True`, prunes omitted resources managed by `field_manager` matching `prune_labels` |
| `autoscale` | `k8s.autoscale(kind, name, min=1, max=10, cpu_percent=80, namespace="", timeout="")` | `AttrDict` | Create a HorizontalPodAutoscaler |
| `can_i` | `k8s.can_i(verb, resource, name="", namespace="", subresource="", group="", user="", groups=None, timeout="")` | `struct` | Check RBAC authorization via `SelfSubjectAccessReview` or impersonated `SubjectAccessReview` (`allowed`, `denied`, `reason`, `evaluation_error`) |
| `certificate_approve` | `k8s.certificate_approve(name, message="", reason="", timeout="")` | `struct` | Approve a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) |
| `certificate_deny` | `k8s.certificate_deny(name, message="", reason="", timeout="")` | `struct` | Deny a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) |
| `claims` | `k8s.claims(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `resource.k8s.io/v1` `ResourceClaim` objects for Dynamic Resource Allocation (DRA) |
| `close` | `k8s.client.close()` | `None` | Close any active SSH bastion tunnel attached to this client |
| `condition` | `k8s.client.condition` | `k8s.condition` | Symmetric client-bound condition namespace (`get`, `set`) |
| `context` | `k8s.context()` | `string` | Current kubeconfig context name |
| `contexts` | `k8s.contexts(kubeconfig="")` | `struct` | List available kubeconfig contexts offline without cluster calls (`current`, `contexts` list of `name`, `cluster`, `user`, `namespace`, `current`; requires `fs.read`) |
| `controller` | `k8s.client.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)` | `k8s.controller` | Create a composable controller bound to this client |
| `cordon` | `k8s.cordon(node, dry_run=False, timeout="")` | `AttrDict` | Mark a node unschedulable |
| `cp` | `k8s.cp(pod, src, dst, namespace="", container="", timeout="")` | `struct` | Copy single files or directories to/from a pod over WebSocket/SPDY fallback (`files`, `bytes`, `direction`, `dry_run`, `source`). Windows drive paths (`C:\...`) and `\\` UNC paths stay local |
| `create` | `k8s.create(manifest, namespace="", dry_run=False, timeout="")` | `AttrDict or list[AttrDict]` | Create resource(s) from a manifest (single `AttrDict`, or `list[AttrDict]` for list or multi-doc YAML) |
| `create_token` | `k8s.create_token(service_account, namespace="", duration="1h", audiences=None, bound_pod="", bound_pod_uid="", timeout="")` | `struct` | Mint a bound ServiceAccount token via `TokenRequest` (`token`, `expiration_timestamp`, `service_account`, `namespace`; requires `k8s.admin`) |
| `debug_node` | `k8s.debug_node(node, image="ubuntu", command=None, namespace="default", timeout="3m")` | `struct` | Run a privileged host-debugging pod mounting `/` at `/host` on a node with guaranteed cleanup (`stdout`, `stderr`, `code`, `pod`, `node`, `namespace`, `cleaned_up`). Requires `--sandbox-call-allow=k8s.admin` (or unconfined) |
| `debug_pod` | `k8s.debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, copy_to="", share_processes=False, cleanup=None, namespace="", timeout="3m")` | `struct` | Attach an ephemeral container or clone the pod (`copy_to` with optional `share_processes`) for zero-shell diagnostics (`stdout`, `stderr`, `code`, `container`, `pod`, `copied_from`, `cleaned_up`). `cleanup` defaults to `True` when `command` is set and `False` otherwise |
| `delete` | `k8s.delete(kind, name="", namespace="", labels="", ignore_not_found=False, wait=False, propagation="Background", dry_run=False, timeout="")` | `struct` | Delete resources by name or label selector with optional 404 suppression and termination wait (`deleted`, `count`, `not_found`) |
| `deploy` | `k8s.deploy(name, image, replicas=1, port=0, namespace="", labels=None, env=None, timeout="")` | `struct` | Create a Deployment (`deployment`, `service`) |
| `describe` | `k8s.describe(kind, name, namespace="", timeout="")` | `struct` | Return detailed description of a resource (`resource` `AttrDict`, `conditions` `list[AttrDict]`, `events` `list[struct]`) |
| `diff` | `k8s.diff(manifest, namespace="", field_manager="starkite", timeout="")` | `struct or list[struct]` | Server-side apply dry-run diff against live cluster state (`name`, `kind`, `namespace`, `has_drift`, `drifted_fields`, `conflicts`, `diff`, `live`, `merged`) |
| `drain` | `k8s.drain(node, force=False, ignore_daemonsets=False, delete_emptydir_data=False, grace_period=-1, dry_run=False, timeout="3m")` | `struct` | Drain a node by evicting evictable pods via `/eviction` subresources with PDB retry handling (`node`, `evicted`, `errors`) |
| `event` | `k8s.event(obj, reason, message, type="Normal", namespace="")` | `AttrDict` | Emit a Kubernetes event attached to `obj`. `type` can be `"Normal"` or `"Warning"` |
| `events` | `k8s.events(target=None, kind="", name="", namespace="", all_namespaces=False, type="", reason="", since="", limit=0, labels="", fields="", timeout="")` | `list[struct]` | Query diagnostic event streams with dual-API normalization (`events.k8s.io/v1` and `core/v1`). Also accepts `obj` alias and positional `events(obj)` or `events(kind, name)` forms; returns immutable event `struct`s (`.regarding` `struct`, `.raw` `AttrDict`) sorted newest first |
| `evict` | `k8s.evict(name, namespace="", grace_period=-1, dry_run=False, timeout="")` | `struct` | Evict a Pod via `/eviction` subresource, honoring `PodDisruptionBudgets` (`evicted`, `name`, `namespace`, `dry_run`) |
| `exec` | `k8s.exec(name, command, namespace="", container="", stdin="", timeout="")` | `struct` | Run a command in a pod with optional `stdin` over KEP-4006 WebSocket with SPDY fallback (`stdout`, `stderr`, `code`) |
| `explain` | `k8s.explain(kind, field="", recursive=False, timeout="")` | `struct` | Inspect OpenAPI v3 schema docs for a kind or dotted field path (`kind`, `group`, `version`, `field`, `type`, `description`, `required`, `fields`) |
| `expose` | `k8s.expose(kind, name, port, target_port=0, type="ClusterIP", namespace="", timeout="")` | `AttrDict` | Expose a resource as a Service |
| `finalizer` | `k8s.client.finalizer` | `k8s.finalizer` | Symmetric client-bound finalizer namespace (`has`, `add`, `remove`) |
| `fleet` | `k8s.client.fleet(kind="Pod", namespace="", labels={}, label_selector="", fields="", timeout="")` | `Fleet` | Build an execution fleet targeting nodes or pods from this client |
| `get` | `k8s.get(kind, name, namespace="", timeout="")` | `AttrDict` | Get a single resource |
| `label` | `k8s.label(kind, name, labels, namespace="", timeout="")` | `AttrDict` | Set labels on a resource (pass `None` as a key value to delete it) |
| `list` | `k8s.list(kind, namespace="", all_namespaces=False, labels="", fields="", timeout="")` | `list[AttrDict]` | List resources in a namespace or across all namespaces with optional label/field selectors |
| `logs` | `k8s.logs(name="", kind="", selector="", namespace="", container="", all_containers=False, tail=0, limit_bytes=10485760, since="", previous=False, timeout="")` | `string or dict` | Fetch logs from a pod, `kind/name` workload/service target, or label `selector`. Returns `string` for a single pod, or `dict` (`{pod: log}` / `{container: log}` / `{pod: {container: log}}`) for multi-pod or `all_containers=True` |
| `logs_follow` | `k8s.logs_follow(name, handler=, namespace="", container="", tail=0, timeout="")` | `int` | Stream logs, calling required keyword `handler(line)` per line (returning `False` stops early), returning delivered line count |
| `namespace_name` | `k8s.namespace_name()` | `string` | Default namespace for the current context |
| `patch` | `k8s.patch(kind, name, patch, namespace="", type="merge", dry_run=False, timeout="")` | `AttrDict` | Patch a resource. `type`: `"merge"`, `"strategic"`, or `"json"` |
| `port_forward` | `k8s.port_forward(name, port, local_port=0, namespace="", kind="")` | `k8s.port_forward` | Forward a local port to a pod, `svc/`, `deploy/`, or `statefulset/` Ready pod port (resolving Service `targetPort`) over WebSocket/SPDY fallback |
| `pvcs` | `k8s.pvcs(namespace="", all_namespaces=False, labels="", timeout="")` | `list[AttrDict]` | List `PersistentVolumeClaim` objects |
| `pvs` | `k8s.pvs(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `PersistentVolume` objects |
| `resize` | `k8s.resize(name, container, cpu="", memory="", requests=None, limits=None, namespace="", timeout="30s")` | `AttrDict` | Resize CPU and memory allocations of a running container in-place without pod restart |
| `rollout` | `k8s.rollout(kind, name, action="status", namespace="", revision=0, wait=False, timeout="")` | `struct, list[struct], or AttrDict` | Manage rollouts. `"status"` returns `struct(replicas, ready, updated, available, generation, observed_generation, complete)`; `"history"` returns `list[struct(revision, creation_timestamp, images, change_cause, current)]`; `"restart"`, `"pause"`, `"resume"`, `"undo"` return updated `AttrDict` (with optional `wait=True`) |
| `route` | `k8s.route(name, gateway=, service=, port=, prefix="/", host="", namespace="", timeout="")` | `struct` | Create or update an HTTPRoute binding a Gateway (`string`, `KubeResource`, or `AttrDict`) to a Service backend (`route`, `gateway`, `service`, `port`, `prefix`, `namespace`) |
| `run` | `k8s.run(name, image, command=None, namespace="", restart="Never", rm=False, timeout="3m")` | `struct` | Run a one-off Pod (`name`, `logs`) |
| `scale` | `k8s.scale(kind, name, replicas, namespace="", timeout="")` | `AttrDict` | Scale a resource to the given replica count |
| `server` | `k8s.client.server()` | `string or None` | Return configured API server URL |
| `set_env` | `k8s.set_env(kind, name, env, namespace="", container="", timeout="")` | `AttrDict` | Set environment variables on a resource |
| `set_image` | `k8s.set_image(kind, name, container, image, namespace="", timeout="")` | `AttrDict` | Update the container image of a resource |
| `set_resources` | `k8s.set_resources(kind, name, requests=None, limits=None, namespace="", container="", timeout="")` | `AttrDict` | Set resource requests and limits |
| `status` | `k8s.status(obj, status, namespace="", timeout="")` | `AttrDict` | Update the status subresource of a resource. Pass the resource as `obj` and the new status dict as `status` |
| `storage_classes` | `k8s.storage_classes(labels="", timeout="")` | `list[AttrDict]` | List cluster-scoped `StorageClass` objects |
| `taint` | `k8s.taint(node, key, value="", effect="NoSchedule", dry_run=False, timeout="")` | `AttrDict` | Add a taint to a node. `effect`: `"NoSchedule"`, `"PreferNoSchedule"`, or `"NoExecute"` |
| `tls_server_name` | `k8s.client.tls_server_name()` | `string or None` | Return configured TLS SNI server name override |
| `top_nodes` | `k8s.top_nodes(sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage (`cpu_usage`, `memory_usage`, `cpu_percent`, `memory_percent`, `metrics_available`) plus `capacity` and `allocatable` (`AttrDict`) per node |
| `top_pods` | `k8s.top_pods(namespace="", all_namespaces=False, labels="", containers=False, sort_by="", timeout="")` | `list[struct]` | Live CPU/memory usage and summed requests per pod (`name`, `namespace`, `status`, `cpu_usage`, `memory_usage`, `cpu_request`, `memory_request`, `metrics_available`, `containers`) |
| `triage` | `k8s.triage(kind, name="", namespace="", timeout="")` | `struct` | Diagnose workload or pod failures including scheduling, OOMKilled, crash loops, image pull errors, mount errors, and probe failures with guidance (`is_healthy`, `kind`, `name`, `namespace`, `primary_reason`, `exit_code`, `restart_count`, `failed_probe`, `previous_logs`, `events`, `guidance`) |
| `try_annotate` | `k8s.try_annotate(kind, name, annotations, namespace="", timeout="")` | `Result` | Set annotations on a resource (pass `None` as a key value to delete it) Returns a Result instead of raising. |
| `try_api_resources` | `k8s.try_api_resources()` | `Result` | Available API resources (`name`, `kind`, `group_version`, `namespaced`, `verbs`) Returns a Result instead of raising. |
| `try_apply` | `k8s.try_apply(manifest, namespace="", owner=None, field_manager="starkite", dry_run=False, force=False, prune=False, prune_labels={}, timeout="")` | `Result` | Apply resource(s) (server-side apply). Pass `owner` to inject `ownerReferences`; when `prune=True`, prunes omitted resources managed by `field_manager` matching `prune_labels` Returns a Result instead of raising. |
| `try_autoscale` | `k8s.try_autoscale(kind, name, min=1, max=10, cpu_percent=80, namespace="", timeout="")` | `Result` | Create a HorizontalPodAutoscaler Returns a Result instead of raising. |
| `try_can_i` | `k8s.try_can_i(verb, resource, name="", namespace="", subresource="", group="", user="", groups=None, timeout="")` | `Result` | Check RBAC authorization via `SelfSubjectAccessReview` or impersonated `SubjectAccessReview` (`allowed`, `denied`, `reason`, `evaluation_error`) Returns a Result instead of raising. |
| `try_certificate_approve` | `k8s.try_certificate_approve(name, message="", reason="", timeout="")` | `Result` | Approve a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) Returns a Result instead of raising. |
| `try_certificate_deny` | `k8s.try_certificate_deny(name, message="", reason="", timeout="")` | `Result` | Deny a pending `CertificateSigningRequest` (`name`, `status`, `approved`, `denied`, `reason`, `message`; requires `k8s.admin`) Returns a Result instead of raising. |
| `try_claims` | `k8s.try_claims(namespace="", all_namespaces=False, labels="", timeout="")` | `Result` | List `resource.k8s.io/v1` `ResourceClaim` objects for Dynamic Resource Allocation (DRA) Returns a Result instead of raising. |
| `try_close` | `k8s.client.try_close()` | `Result` | Close any active SSH bastion tunnel attached to this client Returns a Result instead of raising. |
| `try_context` | `k8s.try_context()` | `Result` | Current kubeconfig context name Returns a Result instead of raising. |
| `try_contexts` | `k8s.try_contexts(kubeconfig="")` | `Result` | List available kubeconfig contexts offline without cluster calls (`current`, `contexts` list of `name`, `cluster`, `user`, `namespace`, `current`; requires `fs.read`) Returns a Result instead of raising. |
| `try_controller` | `k8s.client.try_controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)` | `Result` | Create a composable controller bound to this client Returns a Result instead of raising. |
| `try_cordon` | `k8s.try_cordon(node, dry_run=False, timeout="")` | `Result` | Mark a node unschedulable Returns a Result instead of raising. |
| `try_cp` | `k8s.try_cp(pod, src, dst, namespace="", container="", timeout="")` | `Result` | Copy single files or directories to/from a pod over WebSocket/SPDY fallback (`files`, `bytes`, `direction`, `dry_run`, `source`). Windows drive paths (`C:\...`) and `\\` UNC paths stay local Returns a Result instead of raising. |
| `try_create` | `k8s.try_create(manifest, namespace="", dry_run=False, timeout="")` | `Result` | Create resource(s) from a manifest (single `AttrDict`, or `list[AttrDict]` for list or multi-doc YAML) Returns a Result instead of raising. |
| `try_create_token` | `k8s.try_create_token(service_account, namespace="", duration="1h", audiences=None, bound_pod="", bound_pod_uid="", timeout="")` | `Result` | Mint a bound ServiceAccount token via `TokenRequest` (`token`, `expiration_timestamp`, `service_account`, `namespace`; requires `k8s.admin`) Returns a Result instead of raising. |
| `try_debug_node` | `k8s.try_debug_node(node, image="ubuntu", command=None, namespace="default", timeout="3m")` | `Result` | Run a privileged host-debugging pod mounting `/` at `/host` on a node with guaranteed cleanup (`stdout`, `stderr`, `code`, `pod`, `node`, `namespace`, `cleaned_up`). Requires `--sandbox-call-allow=k8s.admin` (or unconfined) Returns a Result instead of raising. |
| `try_debug_pod` | `k8s.try_debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, copy_to="", share_processes=False, cleanup=None, namespace="", timeout="3m")` | `Result` | Attach an ephemeral container or clone the pod (`copy_to` with optional `share_processes`) for zero-shell diagnostics (`stdout`, `stderr`, `code`, `container`, `pod`, `copied_from`, `cleaned_up`). `cleanup` defaults to `True` when `command` is set and `False` otherwise Returns a Result instead of raising. |
| `try_delete` | `k8s.try_delete(kind, name="", namespace="", labels="", ignore_not_found=False, wait=False, propagation="Background", dry_run=False, timeout="")` | `Result` | Delete resources by name or label selector with optional 404 suppression and termination wait (`deleted`, `count`, `not_found`) Returns a Result instead of raising. |
| `try_deploy` | `k8s.try_deploy(name, image, replicas=1, port=0, namespace="", labels=None, env=None, timeout="")` | `Result` | Create a Deployment (`deployment`, `service`) Returns a Result instead of raising. |
| `try_describe` | `k8s.try_describe(kind, name, namespace="", timeout="")` | `Result` | Return detailed description of a resource (`resource` `AttrDict`, `conditions` `list[AttrDict]`, `events` `list[struct]`) Returns a Result instead of raising. |
| `try_diff` | `k8s.try_diff(manifest, namespace="", field_manager="starkite", timeout="")` | `Result` | Server-side apply dry-run diff against live cluster state (`name`, `kind`, `namespace`, `has_drift`, `drifted_fields`, `conflicts`, `diff`, `live`, `merged`) Returns a Result instead of raising. |
| `try_drain` | `k8s.try_drain(node, force=False, ignore_daemonsets=False, delete_emptydir_data=False, grace_period=-1, dry_run=False, timeout="3m")` | `Result` | Drain a node by evicting evictable pods via `/eviction` subresources with PDB retry handling (`node`, `evicted`, `errors`) Returns a Result instead of raising. |
| `try_event` | `k8s.try_event(obj, reason, message, type="Normal", namespace="")` | `Result` | Emit a Kubernetes event attached to `obj`. `type` can be `"Normal"` or `"Warning"` Returns a Result instead of raising. |
| `try_events` | `k8s.try_events(target=None, kind="", name="", namespace="", all_namespaces=False, type="", reason="", since="", limit=0, labels="", fields="", timeout="")` | `Result` | Query diagnostic event streams with dual-API normalization (`events.k8s.io/v1` and `core/v1`). Also accepts `obj` alias and positional `events(obj)` or `events(kind, name)` forms; returns immutable event `struct`s (`.regarding` `struct`, `.raw` `AttrDict`) sorted newest first Returns a Result instead of raising. |
| `try_evict` | `k8s.try_evict(name, namespace="", grace_period=-1, dry_run=False, timeout="")` | `Result` | Evict a Pod via `/eviction` subresource, honoring `PodDisruptionBudgets` (`evicted`, `name`, `namespace`, `dry_run`) Returns a Result instead of raising. |
| `try_exec` | `k8s.try_exec(name, command, namespace="", container="", stdin="", timeout="")` | `Result` | Run a command in a pod with optional `stdin` over KEP-4006 WebSocket with SPDY fallback (`stdout`, `stderr`, `code`) Returns a Result instead of raising. |
| `try_explain` | `k8s.try_explain(kind, field="", recursive=False, timeout="")` | `Result` | Inspect OpenAPI v3 schema docs for a kind or dotted field path (`kind`, `group`, `version`, `field`, `type`, `description`, `required`, `fields`) Returns a Result instead of raising. |
| `try_expose` | `k8s.try_expose(kind, name, port, target_port=0, type="ClusterIP", namespace="", timeout="")` | `Result` | Expose a resource as a Service Returns a Result instead of raising. |
| `try_fleet` | `k8s.client.try_fleet(kind="Pod", namespace="", labels={}, label_selector="", fields="", timeout="")` | `Result` | Build an execution fleet targeting nodes or pods from this client Returns a Result instead of raising. |
| `try_get` | `k8s.try_get(kind, name, namespace="", timeout="")` | `Result` | Get a single resource Returns a Result instead of raising. |
| `try_label` | `k8s.try_label(kind, name, labels, namespace="", timeout="")` | `Result` | Set labels on a resource (pass `None` as a key value to delete it) Returns a Result instead of raising. |
| `try_list` | `k8s.try_list(kind, namespace="", all_namespaces=False, labels="", fields="", timeout="")` | `Result` | List resources in a namespace or across all namespaces with optional label/field selectors Returns a Result instead of raising. |
| `try_logs` | `k8s.try_logs(name="", kind="", selector="", namespace="", container="", all_containers=False, tail=0, limit_bytes=10485760, since="", previous=False, timeout="")` | `Result` | Fetch logs from a pod, `kind/name` workload/service target, or label `selector`. Returns `string` for a single pod, or `dict` (`{pod: log}` / `{container: log}` / `{pod: {container: log}}`) for multi-pod or `all_containers=True` Returns a Result instead of raising. |
| `try_logs_follow` | `k8s.try_logs_follow(name, handler=, namespace="", container="", tail=0, timeout="")` | `Result` | Stream logs, calling required keyword `handler(line)` per line (returning `False` stops early), returning delivered line count Returns a Result instead of raising. |
| `try_namespace_name` | `k8s.try_namespace_name()` | `Result` | Default namespace for the current context Returns a Result instead of raising. |
| `try_patch` | `k8s.try_patch(kind, name, patch, namespace="", type="merge", dry_run=False, timeout="")` | `Result` | Patch a resource. `type`: `"merge"`, `"strategic"`, or `"json"` Returns a Result instead of raising. |
| `try_port_forward` | `k8s.try_port_forward(name, port, local_port=0, namespace="", kind="")` | `Result` | Forward a local port to a pod, `svc/`, `deploy/`, or `statefulset/` Ready pod port (resolving Service `targetPort`) over WebSocket/SPDY fallback Returns a Result instead of raising. |
| `try_pvcs` | `k8s.try_pvcs(namespace="", all_namespaces=False, labels="", timeout="")` | `Result` | List `PersistentVolumeClaim` objects Returns a Result instead of raising. |
| `try_pvs` | `k8s.try_pvs(labels="", timeout="")` | `Result` | List cluster-scoped `PersistentVolume` objects Returns a Result instead of raising. |
| `try_resize` | `k8s.try_resize(name, container, cpu="", memory="", requests=None, limits=None, namespace="", timeout="30s")` | `Result` | Resize CPU and memory allocations of a running container in-place without pod restart Returns a Result instead of raising. |
| `try_rollout` | `k8s.try_rollout(kind, name, action="status", namespace="", revision=0, wait=False, timeout="")` | `Result` | Manage rollouts. `"status"` returns `struct(replicas, ready, updated, available, generation, observed_generation, complete)`; `"history"` returns `list[struct(revision, creation_timestamp, images, change_cause, current)]`; `"restart"`, `"pause"`, `"resume"`, `"undo"` return updated `AttrDict` (with optional `wait=True`) Returns a Result instead of raising. |
| `try_route` | `k8s.try_route(name, gateway=, service=, port=, prefix="/", host="", namespace="", timeout="")` | `Result` | Create or update an HTTPRoute binding a Gateway (`string`, `KubeResource`, or `AttrDict`) to a Service backend (`route`, `gateway`, `service`, `port`, `prefix`, `namespace`) Returns a Result instead of raising. |
| `try_run` | `k8s.try_run(name, image, command=None, namespace="", restart="Never", rm=False, timeout="3m")` | `Result` | Run a one-off Pod (`name`, `logs`) Returns a Result instead of raising. |
| `try_scale` | `k8s.try_scale(kind, name, replicas, namespace="", timeout="")` | `Result` | Scale a resource to the given replica count Returns a Result instead of raising. |
| `try_server` | `k8s.client.try_server()` | `Result` | Return configured API server URL Returns a Result instead of raising. |
| `try_set_env` | `k8s.try_set_env(kind, name, env, namespace="", container="", timeout="")` | `Result` | Set environment variables on a resource Returns a Result instead of raising. |
| `try_set_image` | `k8s.try_set_image(kind, name, container, image, namespace="", timeout="")` | `Result` | Update the container image of a resource Returns a Result instead of raising. |
| `try_set_resources` | `k8s.try_set_resources(kind, name, requests=None, limits=None, namespace="", container="", timeout="")` | `Result` | Set resource requests and limits Returns a Result instead of raising. |
| `try_status` | `k8s.try_status(obj, status, namespace="", timeout="")` | `Result` | Update the status subresource of a resource. Pass the resource as `obj` and the new status dict as `status` Returns a Result instead of raising. |
| `try_storage_classes` | `k8s.try_storage_classes(labels="", timeout="")` | `Result` | List cluster-scoped `StorageClass` objects Returns a Result instead of raising. |
| `try_taint` | `k8s.try_taint(node, key, value="", effect="NoSchedule", dry_run=False, timeout="")` | `Result` | Add a taint to a node. `effect`: `"NoSchedule"`, `"PreferNoSchedule"`, or `"NoExecute"` Returns a Result instead of raising. |
| `try_tls_server_name` | `k8s.client.try_tls_server_name()` | `Result` | Return configured TLS SNI server name override Returns a Result instead of raising. |
| `try_top_nodes` | `k8s.try_top_nodes(sort_by="", timeout="")` | `Result` | Live CPU/memory usage (`cpu_usage`, `memory_usage`, `cpu_percent`, `memory_percent`, `metrics_available`) plus `capacity` and `allocatable` (`AttrDict`) per node Returns a Result instead of raising. |
| `try_top_pods` | `k8s.try_top_pods(namespace="", all_namespaces=False, labels="", containers=False, sort_by="", timeout="")` | `Result` | Live CPU/memory usage and summed requests per pod (`name`, `namespace`, `status`, `cpu_usage`, `memory_usage`, `cpu_request`, `memory_request`, `metrics_available`, `containers`) Returns a Result instead of raising. |
| `try_triage` | `k8s.try_triage(kind, name="", namespace="", timeout="")` | `Result` | Diagnose workload or pod failures including scheduling, OOMKilled, crash loops, image pull errors, mount errors, and probe failures with guidance (`is_healthy`, `kind`, `name`, `namespace`, `primary_reason`, `exit_code`, `restart_count`, `failed_probe`, `previous_logs`, `events`, `guidance`) Returns a Result instead of raising. |
| `try_uncordon` | `k8s.try_uncordon(node, dry_run=False, timeout="")` | `Result` | Re-enable scheduling on a node Returns a Result instead of raising. |
| `try_untaint` | `k8s.try_untaint(node, key, dry_run=False, timeout="")` | `Result` | Remove a taint from a node by key Returns a Result instead of raising. |
| `try_validate` | `k8s.try_validate(manifest, policy=None, expression="", strict=False)` | `Result` | Evaluate CEL validation policies or expressions against a manifest client-side prior to cluster submission (`valid`, `message`, `violations`) Returns a Result instead of raising. |
| `try_version` | `k8s.try_version()` | `Result` | Kubernetes server version info (`major`, `minor`, `git_version`, `platform`) Returns a Result instead of raising. |
| `try_wait_for` | `k8s.try_wait_for(kind, name="", condition="ready", status="True", namespace="", labels="", predicate=None, timeout="3m")` | `Result` | Block until named or selector-matched resource(s) reach `condition == status` or satisfy custom `predicate(obj)` (`ready`, `resource`, `resources`, `message`) Returns a Result instead of raising. |
| `try_watch` | `k8s.try_watch(kind, namespace="", all_namespaces=False, labels="", timeout="", handler=None)` | `Result` | Watch a resource kind across one or all namespaces. If `handler` is supplied, call `handler(event_type, obj)` per event and return event count; otherwise collect `struct(type, object)` items (`object` is `AttrDict`) Returns a Result instead of raising. |
| `try_whoami` | `k8s.try_whoami(timeout="")` | `Result` | Inspect current authenticated identity via `SelfSubjectReview` (`username`, `uid`, `groups`, `extra`) Returns a Result instead of raising. |
| `uncordon` | `k8s.uncordon(node, dry_run=False, timeout="")` | `AttrDict` | Re-enable scheduling on a node |
| `untaint` | `k8s.untaint(node, key, dry_run=False, timeout="")` | `AttrDict` | Remove a taint from a node by key |
| `validate` | `k8s.validate(manifest, policy=None, expression="", strict=False)` | `struct` | Evaluate CEL validation policies or expressions against a manifest client-side prior to cluster submission (`valid`, `message`, `violations`) |
| `version` | `k8s.version()` | `struct` | Kubernetes server version info (`major`, `minor`, `git_version`, `platform`) |
| `wait_for` | `k8s.wait_for(kind, name="", condition="ready", status="True", namespace="", labels="", predicate=None, timeout="3m")` | `struct` | Block until named or selector-matched resource(s) reach `condition == status` or satisfy custom `predicate(obj)` (`ready`, `resource`, `resources`, `message`) |
| `watch` | `k8s.watch(kind, namespace="", all_namespaces=False, labels="", timeout="", handler=None)` | `list[struct] or int` | Watch a resource kind across one or all namespaces. If `handler` is supplied, call `handler(event_type, obj)` per event and return event count; otherwise collect `struct(type, object)` items (`object` is `AttrDict`) |
| `whoami` | `k8s.whoami(timeout="")` | `struct` | Inspect current authenticated identity via `SelfSubjectReview` (`username`, `uid`, `groups`, `extra`) |

#### Exported Type `k8s.condition` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `get` | `k8s.condition.get(obj, type)` | `AttrDict or None` | Query a condition by `type` (e.g., `"Ready"`) from `obj.status.conditions` |
| `set` | `k8s.condition.set(obj, type, status="True", reason="", message="", observed_generation=True, namespace="", timeout="")` | `AttrDict` | Set or update a condition in `obj.status.conditions` and persist it via status subresource |
| `try_get` | `k8s.condition.try_get(obj, type)` | `Result` | Query a condition by `type` (e.g., `"Ready"`) from `obj.status.conditions` Returns a Result instead of raising. |
| `try_set` | `k8s.condition.try_set(obj, type, status="True", reason="", message="", observed_generation=True, namespace="", timeout="")` | `Result` | Set or update a condition in `obj.status.conditions` and persist it via status subresource Returns a Result instead of raising. |

#### Exported Type `k8s.controller` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `filter` | `k8s.controller.filter(fn)` | `None` | Register pre-enqueue predicate `fn(event, obj) -> bool` |
| `leader_election` | `k8s.controller.leader_election(id="", namespace="", identity="")` | `None` | Enable `coordination.k8s.io/v1` `Lease` HA leader election (`id` defaults to `<kind>-controller`) |
| `on_create` | `k8s.controller.on_create(fn)` | `None` | Register edge-triggered `ADDED` handler `fn(obj)` |
| `on_delete` | `k8s.controller.on_delete(fn)` | `None` | Register `DELETED` notification handler `fn(obj)` |
| `on_finalize` | `k8s.controller.on_finalize(fn, name="")` | `None` | Register teardown handler `fn(obj)` run when `deletionTimestamp` is set (`name` defaults to `<resource>.<group>/finalizer` or `<resource>/finalizer`) |
| `on_reconcile` | `k8s.controller.on_reconcile(fn)` | `None` | Register active-object reconcile handler `fn(obj)` (called only when `deletionTimestamp` is unset and event is not `DELETED`; returns `None`, requeue duration string, or `list[KubeResource]`) |
| `on_update` | `k8s.controller.on_update(fn)` | `None` | Register edge-triggered `MODIFIED` handler `fn(old, new)` with cached prior object |
| `retry` | `k8s.controller.retry(max_retries=5, backoff="5s")` | `None` | Configure workqueue exponential retry cap and base backoff duration |
| `run` | `k8s.controller.run()` | `None` | Start the controller and block until interrupted (`SIGINT`/`SIGTERM`) or `stop()` |
| `start` | `k8s.controller.start()` | `None` | Start the controller in the background |
| `stop` | `k8s.controller.stop()` | `None` | Shut down a running controller and wait for watches, queue, workers, and health server to drain |
| `try_filter` | `k8s.controller.try_filter(fn)` | `Result` | Register pre-enqueue predicate `fn(event, obj) -> bool` Returns a Result instead of raising. |
| `try_leader_election` | `k8s.controller.try_leader_election(id="", namespace="", identity="")` | `Result` | Enable `coordination.k8s.io/v1` `Lease` HA leader election (`id` defaults to `<kind>-controller`) Returns a Result instead of raising. |
| `try_on_create` | `k8s.controller.try_on_create(fn)` | `Result` | Register edge-triggered `ADDED` handler `fn(obj)` Returns a Result instead of raising. |
| `try_on_delete` | `k8s.controller.try_on_delete(fn)` | `Result` | Register `DELETED` notification handler `fn(obj)` Returns a Result instead of raising. |
| `try_on_finalize` | `k8s.controller.try_on_finalize(fn, name="")` | `Result` | Register teardown handler `fn(obj)` run when `deletionTimestamp` is set (`name` defaults to `<resource>.<group>/finalizer` or `<resource>/finalizer`) Returns a Result instead of raising. |
| `try_on_reconcile` | `k8s.controller.try_on_reconcile(fn)` | `Result` | Register active-object reconcile handler `fn(obj)` (called only when `deletionTimestamp` is unset and event is not `DELETED`; returns `None`, requeue duration string, or `list[KubeResource]`) Returns a Result instead of raising. |
| `try_on_update` | `k8s.controller.try_on_update(fn)` | `Result` | Register edge-triggered `MODIFIED` handler `fn(old, new)` with cached prior object Returns a Result instead of raising. |
| `try_retry` | `k8s.controller.try_retry(max_retries=5, backoff="5s")` | `Result` | Configure workqueue exponential retry cap and base backoff duration Returns a Result instead of raising. |
| `try_run` | `k8s.controller.try_run()` | `Result` | Start the controller and block until interrupted (`SIGINT`/`SIGTERM`) or `stop()` Returns a Result instead of raising. |
| `try_start` | `k8s.controller.try_start()` | `Result` | Start the controller in the background Returns a Result instead of raising. |
| `try_stop` | `k8s.controller.try_stop()` | `Result` | Shut down a running controller and wait for watches, queue, workers, and health server to drain Returns a Result instead of raising. |
| `try_watch` | `k8s.controller.try_watch(kind, map=None)` | `Result` | Watch owned child resources (`map=None`) or secondary unowned resources mapped via `map(obj)` returning parent keys (`"ns/name"` or `{"name", "namespace"}`) Returns a Result instead of raising. |
| `watch` | `k8s.controller.watch(kind, map=None)` | `None` | Watch owned child resources (`map=None`) or secondary unowned resources mapped via `map(obj)` returning parent keys (`"ns/name"` or `{"name", "namespace"}`) |

#### Exported Type `k8s.finalizer` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `add` | `k8s.finalizer.add(obj, name, namespace="", timeout="")` | `AttrDict` | Add a finalizer string to `obj.metadata.finalizers` via merge patch |
| `has` | `k8s.finalizer.has(obj, name)` | `bool` | Check if `name` is present in `obj.metadata.finalizers` |
| `remove` | `k8s.finalizer.remove(obj, name, namespace="", timeout="")` | `AttrDict` | Remove a finalizer string from `obj.metadata.finalizers` via merge patch |
| `try_add` | `k8s.finalizer.try_add(obj, name, namespace="", timeout="")` | `Result` | Add a finalizer string to `obj.metadata.finalizers` via merge patch Returns a Result instead of raising. |
| `try_has` | `k8s.finalizer.try_has(obj, name)` | `Result` | Check if `name` is present in `obj.metadata.finalizers` Returns a Result instead of raising. |
| `try_remove` | `k8s.finalizer.try_remove(obj, name, namespace="", timeout="")` | `Result` | Remove a finalizer string from `obj.metadata.finalizers` via merge patch Returns a Result instead of raising. |

#### Exported Type `k8s.obj` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `affinity` | `k8s.obj.affinity(node_affinity={}, pod_affinity={}, pod_anti_affinity={})` | `KubeResource` | Pod scheduling affinity rules |
| `certificate_signing_request` | `k8s.obj.certificate_signing_request(name, request, signer_name, expiration_seconds=0, usages=[], labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `CertificateSigningRequest` manifest (alias `k8s.obj.csr`) |
| `cluster_role` | `k8s.obj.cluster_role(name, rules=[], aggregation_rule={}, labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `ClusterRole` manifest (cluster-scoped) |
| `cluster_role_binding` | `k8s.obj.cluster_role_binding(name, role_ref, subjects=[], labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `ClusterRoleBinding` manifest (cluster-scoped) |
| `cluster_trust_bundle` | `k8s.obj.cluster_trust_bundle(name, trust_bundle, signer_name="", labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `ClusterTrustBundle` manifest |
| `composite_pod_group` | `k8s.obj.composite_pod_group(name, workload_ref, scheduling_policy, parent_composite_pod_group_name="", scheduling_constraints={}, priority_class_name="", priority=0, preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1alpha3` `CompositePodGroup` manifest |
| `config_map` | `k8s.obj.config_map(name, data={}, binary_data={}, from_files=None, from_env_file="", labels={}, annotations={})` | `KubeResource` | Construct a ConfigMap manifest; `from_files` routes UTF-8 to `data` and non-UTF-8 to base64 `binaryData`, and `from_env_file` loads `KEY=value` pairs (both enforce `fs.read` permissions) |
| `container` | `k8s.obj.container(name, image, ports=[], env=[], env_from=[], command=[], args=[], volume_mounts=[], resources=None, claims=[], resize_policy=[], restart_policy="", liveness_probe=None, readiness_probe=None, startup_probe=None, working_dir="", image_pull_policy="", security_context=None, lifecycle={}, termination_message_policy="")` | `KubeResource` | Container specification |
| `container_port` | `k8s.obj.container_port(container_port, name="", protocol="TCP", host_port=0)` | `KubeResource` | Container port definition |
| `crd` | `k8s.obj.crd(group, version, kind, plural, scope="Namespaced", spec={}, status={})` | `CRDResource` | Construct a CustomResourceDefinition manifest |
| `cron_job` | `k8s.obj.cron_job(name, schedule, job_template=None, containers=[], resource_claims=[], time_zone="", starting_deadline_seconds=0, suspend=False, labels={}, annotations={})` | `KubeResource` | Construct a `batch/v1` CronJob manifest |
| `csi_driver` | `k8s.obj.csi_driver(name, attach_required=False, pod_info_on_mount=False, volume_lifecycle_modes=[], storage_capacity=False, fs_group_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `CSIDriver` manifest |
| `csi_storage_capacity` | `k8s.obj.csi_storage_capacity(name, storage_class_name, capacity="", maximum_volume_size="", node_topology={}, labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `CSIStorageCapacity` manifest |
| `csr` | `k8s.obj.csr()` | `None` | - |
| `daemon_set` | `k8s.obj.daemon_set(name, containers=[], resource_claims=[], labels={}, annotations={})` | `KubeResource` | Construct a DaemonSet manifest |
| `deployment` | `k8s.obj.deployment(name, replicas=1, containers=[], resource_claims=[], priority_class_name="", labels={}, annotations={}, selector={}, template=None)` | `KubeResource` | Construct a Deployment manifest |
| `device_class` | `k8s.obj.device_class(name, selectors=[], config=[], extended_resource_name="", labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `DeviceClass` (cluster-scoped) |
| `device_taint_rule` | `k8s.obj.device_taint_rule(name, taint, device_selector={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `DeviceTaintRule` manifest |
| `endpoint_slice` | `k8s.obj.endpoint_slice(name, address_type, endpoints=[], ports=[], labels={}, annotations={})` | `KubeResource` | Construct a `discovery.k8s.io/v1` `EndpointSlice` manifest |
| `env_from` | `k8s.obj.env_from(config_map_ref={}, secret_ref={}, prefix="")` | `KubeResource` | Environment variable source from ConfigMap or Secret |
| `env_var` | `k8s.obj.env_var(name, value="", value_from={})` | `KubeResource` | Environment variable definition |
| `flow_schema` | `k8s.obj.flow_schema(name, priority_level_configuration, matching_precedence=0, distinguisher_method={}, rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `flowcontrol.apiserver.k8s.io/v1` `FlowSchema` manifest |
| `gateway` | `k8s.obj.gateway(name, gateway_class, listeners=[], addresses=[], infrastructure={}, labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `Gateway` manifest |
| `gateway_class` | `k8s.obj.gateway_class(name, controller_name, description="", parameters_ref={}, labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `GatewayClass` manifest (cluster-scoped) |
| `grpc_route` | `k8s.obj.grpc_route(name, parent_refs=[], hostnames=[], rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `GRPCRoute` manifest |
| `horizontal_pod_autoscaler` | `k8s.obj.horizontal_pod_autoscaler(name, scale_target_ref, max_replicas, min_replicas=1, metrics=[], behavior={}, namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `autoscaling/v2` `HorizontalPodAutoscaler` manifest |
| `http_route` | `k8s.obj.http_route(name, parent_refs=[], hostnames=[], rules=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1` `HTTPRoute` manifest |
| `ingress` | `k8s.obj.ingress(name, rules=[], tls=[], ingress_class_name="", labels={}, annotations={})` | `KubeResource` | Construct an Ingress manifest |
| `ingress_class` | `k8s.obj.ingress_class(name, controller="", parameters={}, labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `IngressClass` manifest |
| `ingress_path` | `k8s.obj.ingress_path(path, backend, path_type="Prefix")` | `KubeResource` | Ingress HTTP path entry |
| `ingress_rule` | `k8s.obj.ingress_rule(host="", paths={})` | `KubeResource` | Ingress rule mapping host to HTTP paths |
| `ip_address` | `k8s.obj.ip_address(name, parent_ref, labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `IPAddress` manifest |
| `job` | `k8s.obj.job(name, containers=[], resource_claims=[], completions=1, parallelism=1, completion_mode="", backoff_limit_per_index=0, max_failed_indexes=0, pod_failure_policy={}, success_policy={}, managed_by="", suspend=False, pod_replacement_policy="", scheduling={}, labels={}, annotations={})` | `KubeResource` | Construct a `batch/v1` Job manifest |
| `lease` | `k8s.obj.lease(name, holder_identity="", lease_duration_seconds=0, acquire_time="", renew_time="", lease_transitions=0, strategy="", preferred_holder="", labels={}, annotations={})` | `KubeResource` | Construct a `coordination.k8s.io/v1` `Lease` manifest |
| `lease_candidate` | `k8s.obj.lease_candidate(name, lease_name, binary_version, strategy, ping_time="", renew_time="", emulation_version="", labels={}, annotations={})` | `KubeResource` | Construct a `coordination.k8s.io/v1beta1` `LeaseCandidate` manifest |
| `limit_range` | `k8s.obj.limit_range(name, limits=[], labels={}, annotations={})` | `KubeResource` | Construct a `v1` `LimitRange` manifest |
| `limit_range_item` | `k8s.obj.limit_range_item(type, max={}, min={}, default={}, default_request={}, max_limit_request_ratio={})` | `KubeResource` | LimitRange item specification for containers, pods, or PVCs |
| `map` | `k8s.obj.map()` | `None` | - |
| `mutating_admission_policy` | `k8s.obj.mutating_admission_policy(name, failure_policy="Fail", match_constraints={}, match_conditions=[], mutations=[], reinvocation_policy="", variables=[], param_kind={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingAdmissionPolicy` manifest (cluster-scoped, alias `k8s.obj.map`) |
| `mutating_admission_policy_binding` | `k8s.obj.mutating_admission_policy_binding(name, policy_name, param_ref={}, match_resources={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingAdmissionPolicyBinding` manifest (cluster-scoped) |
| `mutating_webhook_config` | `k8s.obj.mutating_webhook_config(name, webhooks=[], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `MutatingWebhookConfiguration` manifest (cluster-scoped) |
| `namespace` | `k8s.obj.namespace(name, labels={}, annotations={})` | `KubeResource` | Construct a Namespace manifest |
| `network_policy` | `k8s.obj.network_policy(name, pod_selector={}, ingress=[], egress=[], policy_types=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `NetworkPolicy` manifest |
| `pc` | `k8s.obj.pc()` | `None` | - |
| `pdb` | `k8s.obj.pdb()` | `None` | - |
| `persistent_volume` | `k8s.obj.persistent_volume(name, capacity={}, storage="", access_modes=[], storage_class_name="", volume_attributes_class="", reclaim_policy="Retain", host_path={}, nfs={}, csi={}, labels={}, annotations={})` | `KubeResource` | Construct a PersistentVolume manifest (cluster-scoped) |
| `persistent_volume_claim` | `k8s.obj.persistent_volume_claim(name, access_modes=[], storage="", storage_class_name="", volume_attributes_class="", volume_name="", selector={}, data_source={}, data_source_ref={}, labels={}, annotations={})` | `KubeResource` | Construct a PersistentVolumeClaim manifest |
| `pod` | `k8s.obj.pod(name, containers=[], resource_claims=[], restart_policy="Always", host_users=True, priority_class_name="", runtime_class_name="", scheduling_group={}, topology_spread_constraints=[], image_pull_secrets=[], labels={}, annotations={})` | `KubeResource` | Construct a Pod manifest |
| `pod_certificate_request` | `k8s.obj.pod_certificate_request(name, signer_name, pod_name, pod_uid, service_account_name, service_account_uid, node_name, node_uid, stub_pkcs10_request, max_expiration_seconds=0, unverified_user_annotations={}, labels={}, annotations={})` | `KubeResource` | Construct a `certificates.k8s.io/v1` `PodCertificateRequest` manifest |
| `pod_disruption_budget` | `k8s.obj.pod_disruption_budget(name, min_available=None, max_unavailable=None, selector={}, unhealthy_pod_eviction_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `policy/v1` `PodDisruptionBudget` manifest (alias `k8s.obj.pdb`) |
| `pod_group` | `k8s.obj.pod_group(name, scheduling_policy, parent_composite_pod_group_name="", workload_ref={}, scheduling_constraints={}, resource_claims=[], priority_class_name="", priority=0, preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1beta1` `PodGroup` manifest |
| `pod_spec` | `k8s.obj.pod_spec(containers, init_containers=[], volumes=[], restart_policy="Always", node_selector={}, tolerations=[], affinity=None, service_account="", host_network=False, dns_policy="", security_context=None, resource_claims=[], host_users=True, priority_class_name="", runtime_class_name="", topology_spread_constraints=[], image_pull_secrets=[], termination_grace_period_seconds=0, share_process_namespace=False, scheduling_gates=[], scheduling_group={}, readiness_gates=[], os={})` | `KubeResource` | Reusable PodSpec definition |
| `pod_template` | `k8s.obj.pod_template(containers, init_containers=[], volumes=[], restart_policy="", node_selector={}, tolerations=[], affinity=None, service_account="", host_network=False, dns_policy="", security_context=None, resource_claims=[], host_users=True, priority_class_name="", runtime_class_name="", scheduling_group={}, labels={}, annotations={})` | `KubeResource` | Pod template specification with metadata and PodSpec fields |
| `policy_rule` | `k8s.obj.policy_rule(api_groups, resources, verbs)` | `KubeResource` | RBAC PolicyRule definition for Roles and ClusterRoles |
| `priority_class` | `k8s.obj.priority_class(name, value, global_default=False, description="", preemption_policy="", labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1` `PriorityClass` manifest (cluster-scoped, alias `k8s.obj.pc`) |
| `priority_level_configuration` | `k8s.obj.priority_level_configuration(name, type, limited={}, exempt={}, labels={}, annotations={})` | `KubeResource` | Construct a `flowcontrol.apiserver.k8s.io/v1` `PriorityLevelConfiguration` manifest |
| `probe` | `k8s.obj.probe(http_get={}, tcp_socket={}, exec={}, grpc={}, initial_delay_seconds=0, period_seconds=10, timeout_seconds=1, failure_threshold=3, termination_grace_period_seconds=0)` | `KubeResource` | Health probe configuration |
| `quota` | `k8s.obj.quota()` | `None` | - |
| `reference_grant` | `k8s.obj.reference_grant(name, from_refs=[], to_refs=[], labels={}, annotations={})` | `KubeResource` | Construct a `gateway.networking.k8s.io/v1beta1` `ReferenceGrant` manifest (emits `spec.from` and `spec.to`; `from` and `to` also accepted from YAML/dict) |
| `resource_claim` | `k8s.obj.resource_claim(name, device_class="", count=1, allocation_mode="", device_tolerations=[], selectors=[], devices={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceClaim` |
| `resource_claim_template` | `k8s.obj.resource_claim_template(name, spec=None, claim_metadata={}, labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceClaimTemplate` |
| `resource_quota` | `k8s.obj.resource_quota(name, hard={}, scopes=[], scope_selector={}, labels={}, annotations={})` | `KubeResource` | Construct a `v1` `ResourceQuota` manifest (alias `k8s.obj.quota`) |
| `resource_requirements` | `k8s.obj.resource_requirements(requests={}, limits={}, claims=[])` | `KubeResource` | Resource requests, limits, and claim bindings |
| `resource_slice` | `k8s.obj.resource_slice(name, node_name="", node_selector={}, all_nodes=False, per_device_node_selection=False, driver="", pool={}, devices=[], shared_counters=[], labels={}, annotations={})` | `KubeResource` | Construct a `resource.k8s.io/v1` `ResourceSlice` |
| `role` | `k8s.obj.role(name, rules=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `Role` manifest |
| `role_binding` | `k8s.obj.role_binding(name, role_ref, subjects=[], namespace="", labels={}, annotations={})` | `KubeResource` | Construct an `rbac.authorization.k8s.io/v1` `RoleBinding` manifest |
| `role_ref` | `k8s.obj.role_ref(name, kind="Role", api_group="rbac.authorization.k8s.io")` | `KubeResource` | RBAC RoleRef target for RoleBindings and ClusterRoleBindings |
| `runtime_class` | `k8s.obj.runtime_class(name, handler, overhead={}, scheduling={}, labels={}, annotations={})` | `KubeResource` | Construct a `node.k8s.io/v1` `RuntimeClass` manifest |
| `secret` | `k8s.obj.secret(name, data={}, string_data={}, from_files=None, from_env_file="", tls=None, type="Opaque", labels={}, annotations={})` | `KubeResource` | Construct a Secret manifest; `from_files`/`from_env_file` base64-encode values into `data`, and `tls={"cert": ..., "key": ...}` builds a `kubernetes.io/tls` Secret (all enforce `fs.read` permissions) |
| `security_context` | `k8s.obj.security_context(run_as_user=0, run_as_group=0, run_as_non_root=False, read_only_root_filesystem=False, privileged=False, allow_privilege_escalation=False, capabilities={}, se_linux_options={}, seccomp_profile={}, apparmor_profile={}, fs_group=0, fs_group_change_policy="", windows_options={})` | `KubeResource` | Pod or container security context (`read_only_root` is also accepted as an alias for `read_only_root_filesystem`) |
| `service` | `k8s.obj.service(name, ports=[], selector={}, type="ClusterIP", traffic_distribution="", ip_families=[], ip_family_policy="", internal_traffic_policy="", external_traffic_policy="", load_balancer_class="", labels={}, annotations={})` | `KubeResource` | Construct a Service manifest |
| `service_account` | `k8s.obj.service_account(name, labels={}, annotations={})` | `KubeResource` | Construct a ServiceAccount manifest |
| `service_cidr` | `k8s.obj.service_cidr(name, cidrs=[], labels={}, annotations={})` | `KubeResource` | Construct a `networking.k8s.io/v1` `ServiceCIDR` manifest |
| `service_port` | `k8s.obj.service_port(port, target_port=0, name="", protocol="TCP", node_port=0)` | `KubeResource` | Service port definition |
| `stateful_set` | `k8s.obj.stateful_set(name, service_name="", replicas=1, containers=[], resource_claims=[], pod_management_policy="", pvc_retention_policy={}, ordinals={}, labels={}, annotations={})` | `KubeResource` | Construct an `apps/v1` StatefulSet manifest |
| `storage_class` | `k8s.obj.storage_class(name, provisioner="", volume_binding_mode="", reclaim_policy="", allow_volume_expansion=False, parameters={}, mount_options=[], labels={}, annotations={})` | `KubeResource` | Construct a StorageClass manifest (cluster-scoped) |
| `subject` | `k8s.obj.subject(kind, name, namespace="", api_group="")` | `KubeResource` | RBAC binding subject (ServiceAccount, User, or Group) |
| `toleration` | `k8s.obj.toleration(key="", operator="Equal", value="", effect="", toleration_seconds=0)` | `KubeResource` | Pod scheduling toleration entry |
| `vac` | `k8s.obj.vac()` | `None` | - |
| `validating_admission_policy` | `k8s.obj.validating_admission_policy(name, failure_policy="Fail", match_constraints={}, match_conditions=[], validations=[], audit_annotations=[], variables=[], param_kind={}, labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicy` manifest (cluster-scoped, alias `k8s.obj.vap`) |
| `validating_admission_policy_binding` | `k8s.obj.validating_admission_policy_binding(name, policy_name, param_ref={}, match_resources={}, validation_actions=["Deny"], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicyBinding` manifest (cluster-scoped) |
| `validating_webhook_config` | `k8s.obj.validating_webhook_config(name, webhooks=[], labels={}, annotations={})` | `KubeResource` | Construct an `admissionregistration.k8s.io/v1` `ValidatingWebhookConfiguration` manifest (cluster-scoped) |
| `vap` | `k8s.obj.vap()` | `None` | - |
| `volume` | `k8s.obj.volume(name, pvc=None, claim_name="", config_map=None, secret=None, empty_dir=None, ephemeral=None, host_path={}, nfs={}, csi={}, projected={}, downward_api={})` | `KubeResource` | Pod volume definition with ergonomic shortcuts for PVCs, ConfigMaps, Secrets, EmptyDir, and Ephemeral volumes |
| `volume_attributes_class` | `k8s.obj.volume_attributes_class(name, driver_name, parameters={}, labels={}, annotations={})` | `KubeResource` | Construct a `storage.k8s.io/v1` `VolumeAttributesClass` manifest (alias `k8s.obj.vac`) |
| `volume_mount` | `k8s.obj.volume_mount(name, mount_path, sub_path="", sub_path_expr="", read_only=False, mount_propagation="", recursive_read_only="")` | `KubeResource` | Container volume mount specification |
| `workload` | `k8s.obj.workload(name, pod_group_templates, controller_ref={}, composite_pod_group_templates=[], labels={}, annotations={})` | `KubeResource` | Construct a `scheduling.k8s.io/v1beta1` `Workload` manifest |

#### Exported Type `k8s.port_forward` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `local_port` | `k8s.port_forward.local_port` | `int` | Bound local TCP port for the active port-forward session |
| `stop` | `k8s.port_forward.stop()` | `None` | Close the port-forward session and release the local listener (idempotent) |

#### Exported Type `k8s.webhook` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `mutate` | `k8s.webhook.mutate(path, fn)` | `None` | Register mutating webhook handler `fn(obj)` on URL path (returning modified dict/`AttrDict`, or `None` for no patch) |
| `port` | `k8s.webhook.port()` | `int` | Return the bound TCP port (useful when started with `port=0`) |
| `serve` | `k8s.webhook.serve()` | `None` | Start the HTTPS server and block until interrupted (`SIGINT`/`SIGTERM`) or `shutdown()` |
| `shutdown` | `k8s.webhook.shutdown(timeout="")` | `None` | Gracefully drain active connections and shut down the server |
| `start` | `k8s.webhook.start()` | `None` | Start the HTTPS server in the background |
| `try_mutate` | `k8s.webhook.try_mutate(path, fn)` | `Result` | Register mutating webhook handler `fn(obj)` on URL path (returning modified dict/`AttrDict`, or `None` for no patch) Returns a Result instead of raising. |
| `try_port` | `k8s.webhook.try_port()` | `Result` | Return the bound TCP port (useful when started with `port=0`) Returns a Result instead of raising. |
| `try_serve` | `k8s.webhook.try_serve()` | `Result` | Start the HTTPS server and block until interrupted (`SIGINT`/`SIGTERM`) or `shutdown()` Returns a Result instead of raising. |
| `try_shutdown` | `k8s.webhook.try_shutdown(timeout="")` | `Result` | Gracefully drain active connections and shut down the server Returns a Result instead of raising. |
| `try_start` | `k8s.webhook.try_start()` | `Result` | Start the HTTPS server in the background Returns a Result instead of raising. |
| `try_validate` | `k8s.webhook.try_validate(path, fn)` | `Result` | Register validating webhook handler `fn(obj)` on URL path (returning `bool` or `{"allowed": bool, "message": str}`) Returns a Result instead of raising. |
| `validate` | `k8s.webhook.validate(path, fn)` | `None` | Register validating webhook handler `fn(obj)` on URL path (returning `bool` or `{"allowed": bool, "message": str}`) |

### Module `retry`

retry provides retry functionality: do, with_backoff

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `do` | `retry.do(func, max_attempts=3, delay="1s", retry_on=None, on_retry=None, timeout="", jitter=False)` | `RetryResult` | Retry `func` with fixed delay between attempts | `retry.try_do` |
| `with_backoff` | `retry.with_backoff(func, max_attempts=5, delay="500ms", max_delay="30s", backoff_factor=2.0, retry_on=None, on_retry=None, timeout="", jitter=True)` | `RetryResult` | Retry `func` with exponential backoff | `retry.try_with_backoff` |

#### Exported Type `retry.result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `attempts` | `attempts` | `int` | Total number of attempts made |
| `elapsed` | `elapsed` | `string` | Total time spent retrying (Go duration string) |
| `err` | `retry.result.err()` | `None` | - |
| `error` | `error` | `string` | The last error message on failure |
| `errors` | `errors` | `list` | All error messages from failed attempts |
| `ok` | `ok` | `bool` | `True` if the function eventually succeeded |
| `value` | `value` | `any` | The return value on success |

### Module `sql`

sql provides database connectivity: open() returns a connection for queries, execs, and transactions

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `open` | `sql.open()` | `None` | - | `sql.try_open` |
| `stmt` | `sql.stmt()` | `None` | - | `sql.try_stmt` |

#### Exported Type `sql.connection` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `batch` | `sql.connection.batch()` | `None` | - |
| `begin` | `sql.connection.begin()` | `None` | - |
| `close` | `sql.connection.close()` | `None` | - |
| `driver` | `sql.connection.driver()` | `None` | - |
| `exec` | `sql.connection.exec()` | `None` | - |
| `exec_many` | `sql.connection.exec_many()` | `None` | - |
| `insert` | `sql.connection.insert()` | `None` | - |
| `migrate` | `sql.connection.migrate()` | `None` | - |
| `ping` | `sql.connection.ping()` | `None` | - |
| `query` | `query(sql, *params)` | `list of {column: value} dicts` | - |
| `query_column` | `query_column(sql, *params)` | `flat list of the first column` | - |
| `query_each` | `query_each(sql, fn, *params)` | `None; calls fn(row_dict) per row without materializing the full result` | - |
| `query_row` | `query_row(sql, *params)` | `one dict, or None` | - |
| `query_value` | `query_value(sql, *params)` | `first column of the first row, or None` | - |
| `stats` | `sql.connection.stats()` | `None` | - |
| `try_batch` | `sql.connection.try_batch()` | `None` | - |
| `try_begin` | `sql.connection.try_begin()` | `None` | - |
| `try_close` | `sql.connection.try_close()` | `None` | - |
| `try_exec` | `sql.connection.try_exec()` | `None` | - |
| `try_exec_many` | `sql.connection.try_exec_many()` | `None` | - |
| `try_insert` | `sql.connection.try_insert()` | `None` | - |
| `try_migrate` | `sql.connection.try_migrate()` | `None` | - |
| `try_ping` | `sql.connection.try_ping()` | `None` | - |
| `try_query` | `try_query(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_column` | `try_query_column(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_each` | `try_query_each(sql, fn, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_row` | `try_query_row(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_value` | `try_query_value(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_stats` | `sql.connection.try_stats()` | `None` | - |
| `try_tx` | `sql.connection.try_tx()` | `None` | - |
| `tx` | `sql.connection.tx()` | `None` | - |

#### Exported Type `sql.transaction` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `commit` | `sql.transaction.commit()` | `None` | - |
| `exec` | `sql.transaction.exec()` | `None` | - |
| `query` | `query(sql, *params)` | `list of {column: value} dicts` | - |
| `query_column` | `query_column(sql, *params)` | `flat list of the first column` | - |
| `query_row` | `query_row(sql, *params)` | `one dict, or None` | - |
| `query_value` | `query_value(sql, *params)` | `first column of the first row, or None` | - |
| `rollback` | `sql.transaction.rollback()` | `None` | - |
| `try_commit` | `sql.transaction.try_commit()` | `None` | - |
| `try_exec` | `sql.transaction.try_exec()` | `None` | - |
| `try_query` | `try_query(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_column` | `try_query_column(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_row` | `try_query_row(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_query_value` | `try_query_value(sql, *params)` | `Result` | Returns a Result instead of raising. |
| `try_rollback` | `sql.transaction.try_rollback()` | `None` | - |

### Module `ssh`

ssh provides SSH remote execution: config() returns a client for remote commands

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `add_known_host` | `ssh.add_known_host()` | `None` | - | `ssh.try_add_known_host` |
| `check_authorized_key` | `ssh.check_authorized_key()` | `None` | - | `ssh.try_check_authorized_key` |
| `config` | `ssh.config()` | `None` | - | `ssh.try_config` |
| `copy_id` | `ssh.copy_id()` | `None` | - | `ssh.try_copy_id` |
| `exec` | `ssh.exec()` | `None` | - | `ssh.try_exec` |
| `find_known_hosts` | `ssh.find_known_hosts()` | `None` | - | `ssh.try_find_known_hosts` |
| `key_check` | `ssh.key_check()` | `None` | - | `ssh.try_key_check` |
| `keygen` | `ssh.keygen()` | `None` | - | `ssh.try_keygen` |
| `keyscan` | `ssh.keyscan()` | `None` | - | `ssh.try_keyscan` |
| `remove_known_host` | `ssh.remove_known_host()` | `None` | - | `ssh.try_remove_known_host` |
| `scan_host_keys` | `ssh.scan_host_keys()` | `None` | - | `ssh.try_scan_host_keys` |

#### Exported Type `ssh.client` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `add_known_host` | `client.add_known_host(key, host=None, ...)` | `None` | Append host key entry for target host to known_hosts |
| `auth` | `auth` | `struct` | Resolved target authentication struct |
| `check_authorized_key` | `client.check_authorized_key(key, ...)` | `None` | Probe remote hosts for public key authorization without logging in (alias: `client.key_check`) |
| `copy_id` | `client.copy_id(key, ...)` | `None` | Install public key into target hosts' `authorized_keys` |
| `download` | `client.download(src, dst, ...)` | `None` | Download files from target hosts via SCP |
| `exec` | `client.exec(cmd, ...)` | `None` | Execute single command or pipeline across target hosts |
| `exec_max_workers` | `exec_max_workers` | `int` | Concurrency worker limit |
| `exec_on_error` | `exec_on_error` | `string` | Default batch error policy (`"stop"` or `"continue"`) |
| `exec_policy` | `exec_policy` | `string` | Configured execution policy (`"concurrent"` or `"linear"`) |
| `find_known_hosts` | `client.find_known_hosts(host=None, ...)` | `None` | Query entries matching target hosts in known_hosts file |
| `fleet` | `fleet` | `Fleet or None` | Associated fleet instance |
| `hosts` | `hosts` | `list[string]` | List of resolved target host addresses |
| `jump` | `jump` | `struct or None` | Resolved bastion jump struct |
| `key_check` | `ssh.client.key_check()` | `None` | - |
| `keyscan` | `ssh.client.keyscan()` | `None` | - |
| `remove_known_host` | `client.remove_known_host(host=None, ...)` | `None` | Evict stale host key entries matching target hosts |
| `scan_host_keys` | `client.scan_host_keys(...)` | `None` | Discover and inspect public host keys across target hosts (alias: `client.keyscan`) |
| `try_add_known_host` | `client.try_add_known_host(key, host=None, ...)` | `Result` | Append host key entry for target host to known_hosts Returns a Result instead of raising. |
| `try_check_authorized_key` | `client.try_check_authorized_key(key, ...)` | `Result` | Probe remote hosts for public key authorization without logging in (alias: `client.key_check`) Returns a Result instead of raising. |
| `try_copy_id` | `client.try_copy_id(key, ...)` | `Result` | Install public key into target hosts' `authorized_keys` Returns a Result instead of raising. |
| `try_download` | `client.try_download(src, dst, ...)` | `Result` | Download files from target hosts via SCP Returns a Result instead of raising. |
| `try_exec` | `client.try_exec(cmd, ...)` | `Result` | Execute single command or pipeline across target hosts Returns a Result instead of raising. |
| `try_find_known_hosts` | `client.try_find_known_hosts(host=None, ...)` | `Result` | Query entries matching target hosts in known_hosts file Returns a Result instead of raising. |
| `try_key_check` | `ssh.client.try_key_check()` | `None` | - |
| `try_keyscan` | `ssh.client.try_keyscan()` | `None` | - |
| `try_remove_known_host` | `client.try_remove_known_host(host=None, ...)` | `Result` | Evict stale host key entries matching target hosts Returns a Result instead of raising. |
| `try_scan_host_keys` | `client.try_scan_host_keys(...)` | `Result` | Discover and inspect public host keys across target hosts (alias: `client.keyscan`) Returns a Result instead of raising. |
| `try_upload` | `client.try_upload(src, dst, ...)` | `Result` | Upload files or directories to target hosts via SCP Returns a Result instead of raising. |
| `upload` | `client.upload(src, dst, ...)` | `None` | Upload files or directories to target hosts via SCP |

