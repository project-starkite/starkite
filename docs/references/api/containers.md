---
title: "containers"
description: "Docker, Podman, nerdctl, and OrbStack container engine client and shortcuts"
weight: 10
keywords: [containers, docker, podman, nerdctl, orbstack, image, container, exec, logs]
---

The `containers` module manages OCI containers and images against a local or remote Docker, Podman, nerdctl, or OrbStack engine daemon. All functions are auto-loaded in every `.star` script.

## Module Functions

| Function | Returns | Description |
|----------|---------|-------------|
| `containers.config(host=None, timeout="30s")` | `containers.client` | Create an explicit container engine client targeting the discovered or configured daemon socket |
| `containers.run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create and start a container on the default engine |
| `containers.exec(target, command, env=None, user=None, workdir=None)` | `containers.exec_result` | Run a command inside a running container on the default engine |
| `containers.stop(target, timeout=10)` | `None` | Stop a running container |
| `containers.delete(target, force=False, volumes=False)` | `None` | Remove a container (alias for `containers.remove`) |
| `containers.remove(target, force=False, volumes=False)` | `None` | Remove a container and optionally its anonymous volumes |
| `containers.inspect(target)` | `AttrDict` | Return raw engine inspection metadata for a container |
| `containers.list(all=False)` | `list[AttrDict]` | List running containers, or all containers when `all=True` |
| `containers.image_pull(image, auth=None)` | `None` | Pull an image reference from a registry |
| `containers.image_build(path, tag=None, dockerfile="Dockerfile")` | `string` | Build an image from a build context directory and return build logs |
| `containers.image_list(all=False)` | `list[struct]` | List images stored in the engine |
| `containers.image_inspect(image)` | `AttrDict` | Return raw engine inspection metadata for an image |
| `containers.image_remove(image, force=False)` | `None` | Remove an image from local storage |

Every module function and `containers.client` method also exposes a `try_` variant returning a `Result` instead of failing on error.

## Usage Example

```python
client = containers.config(timeout="15s")
if client.ping():
    c = client.run("nginx:alpine", name="web", ports={"80/tcp": 8080})
    res = client.exec(c, ["nginx", "-t"])
    if res.ok:
        print(res.stdout)
    client.stop(c)
    client.delete(c)
```

## `containers.client`

Returned by `containers.config()`.

### Properties

| Property | Type | Description |
|----------|------|-------------|
| `containers.client.endpoint` | `string` | Normalized engine endpoint URL |
| `containers.client.socket` | `string` | Raw daemon socket address bound to the client |

### Methods

| Method | Returns | Description |
|--------|---------|-------------|
| `containers.client.ping()` | `bool` | Ping the container engine daemon |
| `containers.client.version()` | `dict` | Query engine version and API metadata |
| `containers.client.create(image, name="", command=None, ports=None, volumes=None, env=None, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create a stopped container without starting it |
| `containers.client.run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False)` | `AttrDict` | Create and start a container |
| `containers.client.get(id)` | `AttrDict` | Fetch summary container attributes (`id`, `name`, `image`, `status`, `ports`) |
| `containers.client.list(all=False)` | `list[AttrDict]` | List containers |
| `containers.client.start(target)` | `None` | Start a created or stopped container |
| `containers.client.stop(target, timeout=10)` | `None` | Gracefully stop a running container |
| `containers.client.restart(target, timeout=10)` | `None` | Restart a container |
| `containers.client.delete(target, force=False, volumes=False)` | `None` | Remove a container (alias for `remove`) |
| `containers.client.remove(target, force=False, volumes=False)` | `None` | Remove a container |
| `containers.client.wait(target, condition="not-running")` | `int` | Block until a container reaches `condition` and return exit status code |
| `containers.client.inspect(target)` | `AttrDict` | Return full engine inspect payload for a container |
| `containers.client.port(target, port)` | `int` | Resolve the bound host port mapped to container `port` |
| `containers.client.exec(target, command, env=None, user=None, workdir=None)` | `containers.exec_result` | Execute a command inside a container |
| `containers.client.logs(target, follow=False, tail="all", stdout=True, stderr=True)` | `io.reader` | Open a streaming reader over container logs |
| `containers.client.image_list(all=False)` | `list[struct]` | List images as structs (`id`, `size`, `created`, `repo_tags`, `repo_digests`, `labels`) |
| `containers.client.image_pull(image, auth=None)` | `None` | Pull an image reference with optional base64 or dict/struct `auth` |
| `containers.client.image_inspect(image)` | `AttrDict` | Return raw engine inspect payload for an image |
| `containers.client.image_remove(image, force=False)` | `None` | Remove an image |
| `containers.client.image_build(path, tag=None, dockerfile="Dockerfile")` | `string` | Build an image from a local context directory and return logs |
| `containers.client.prune(containers=True, volumes=False, images=False)` | `struct` | Reclaim unused containers, volumes, and images (`containers_deleted`, `volumes_deleted`, `images_deleted`, `space_reclaimed`) |

## `containers.exec_result`

Returned by `containers.exec()` and `containers.client.exec()`. Truthy when `exit_code == 0`.

### Properties

| Property | Type | Description |
|----------|------|-------------|
| `containers.exec_result.exit_code` | `int` | Process exit code (`0` on success) |
| `containers.exec_result.stdout` | `string` | Captured standard output |
| `containers.exec_result.stderr` | `string` | Captured standard error |
| `containers.exec_result.ok` | `bool` | `True` when `exit_code == 0` |
