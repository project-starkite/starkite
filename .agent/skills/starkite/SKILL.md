---
name: starkite
description: >-
  Automate cloud-native infrastructure, systems operations, Kubernetes
  workflows, and local process tasks using the Starkite Starlark DSL. Use when
  writing, reviewing, or debugging Starkite scripts (.star), executing
  cloud/system tasks with kite, or automating workflows across files, HTTP,
  CLI commands, and Kubernetes.
---

# Starkite Automation DSL Skill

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

### Robust File I/O & Path Traversal
```python
def main():
    p = fs.path("data/config.json")
    if p.exists():
        # Safe read with Result handling
        res = p.try_read_text()
        if res.ok:
            log.info("Read %d bytes from %s" % (len(res.value), p.name))
        else:
            log.error("Read failed: %s" % res.error)
```

### Subprocess Execution & Command Piping
```python
def main():
    # Execute system command with argument vector (prevents shell injection)
    res = os.try_exec("git", ["status", "--porcelain"])
    if res.ok:
        stdout = res.stdout.strip()
        if stdout:
            log.warn("Uncommitted changes:\n%s" % stdout)
    else:
        log.error("Command failed with exit code %d: %s" % (res.code, res.error))
```

### Structured Data Transformation (JSON to YAML)
```python
def main():
    raw_json = '{"service": "api", "replicas": 3, "enabled": true}'
    data = json.decode(raw_json)
    data["environment"] = "production"

    # Encode transformed data directly into YAML
    yaml_out = yaml.encode(data)
    fs.write_text("deploy.yaml", yaml_out)
```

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

### Module `args`

args provides declarative command-line argument and flag parsing: string, int, bool, float, list, positional, parse

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bool` | `args.bool(name, ...)` | `None` | Declare a boolean flag | `args.try_bool` |
| `float` | `args.float(name, ...)` | `None` | Declare a floating-point flag with optional range limits | `args.try_float` |
| `int` | `args.int(name, ...)` | `None` | Declare an integer flag with optional range limits | `args.try_int` |
| `list` | `args.list(name, ...)` | `None` | Declare a multi-value flag (repeatable or comma-separated) | `args.try_list` |
| `parse` | `args.parse()` | `ArgsResult` | Parse forwarded script arguments against declared schema | `args.try_parse` |
| `positional` | `args.positional(name, ...)` | `None` | Declare a positional argument | `args.try_positional` |
| `string` | `args.string(name, ...)` | `None` | Declare a string flag | `args.try_string` |

#### Exported Type `args.result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `get` | `args.result.get()` | `None` | - |

### Module `base64`

base64 provides base64 encoding/decoding: file, text, bytes

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bytes` | `base64.bytes(data)` | `base64.source` | Create a Base64 source from raw bytes | `base64.try_bytes` |
| `file` | `base64.file(path)` | `base64.file` | Create a Base64 handle for a file | `base64.try_file` |
| `text` | `base64.text(s)` | `base64.source` | Create a Base64 source from a string | `base64.try_text` |

#### Exported Type `base64.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `decode` | `decode()` | `bytes` | Decode Base64 string to bytes |
| `decode_url` | `decode_url()` | `bytes` | Decode URL-safe Base64 file contents to bytes |
| `encode` | `encode()` | `string` | Encode file contents to standard Base64 |
| `encode_url` | `encode_url()` | `string` | Encode file contents to URL-safe Base64 |
| `path` | `path` | `property` | The file path |
| `try_decode` | `try_decode()` | `Result` | Like `decode`, returns `Result` instead of raising |
| `try_decode_url` | `try_decode_url()` | `Result` | Like `decode_url`, returns `Result` instead of raising |
| `try_encode` | `try_encode()` | `Result` | Like `encode`, returns `Result` instead of raising |
| `try_encode_url` | `try_encode_url()` | `Result` | Like `encode_url`, returns `Result` instead of raising |

#### Exported Type `base64.source` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `data` | `base64.source.data()` | `None` | - |
| `decode` | `decode()` | `bytes` | Decode Base64 string to bytes |
| `decode_url` | `decode_url()` | `bytes` | Decode URL-safe Base64 file contents to bytes |
| `encode` | `encode()` | `string` | Encode file contents to standard Base64 |
| `encode_url` | `encode_url()` | `string` | Encode file contents to URL-safe Base64 |
| `try_decode` | `try_decode()` | `Result` | Like `decode`, returns `Result` instead of raising |
| `try_decode_url` | `try_decode_url()` | `Result` | Like `decode_url`, returns `Result` instead of raising |
| `try_encode` | `try_encode()` | `Result` | Like `encode`, returns `Result` instead of raising |
| `try_encode_url` | `try_encode_url()` | `Result` | Like `encode_url`, returns `Result` instead of raising |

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

### Module `csv`

csv provides CSV file reading/writing: file, from

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `file` | `csv.file(path)` | `csv.file` | Create a file object for reading CSV | `csv.try_file` |
| `source` | `csv.source(data)` | `csv.writer` | Create a writer object from data | `csv.try_source` |

#### Exported Type `csv.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `path` | `f.path` | `string` | The file path |
| `read` | `f.read(sep=",", comment="", skip=0, header=False)` | `list` | Read and parse the CSV file |
| `try_read` | `f.try_read(sep=",", comment="", skip=0, header=False)` | `Result` | Read the file, returning a Result |

#### Exported Type `csv.writer` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `data` | `w.data` | `any` | The underlying data |
| `try_write_file` | `w.try_write_file(path, sep=",", headers=None)` | `Result` | Write CSV to a file, returning a Result |
| `write_file` | `w.write_file(path, sep=",", headers=None)` | `None` | Write CSV to a file |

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

### Module `fmt`

fmt provides formatting functions: printf, println, sprintf

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `printf` | `fmt.printf(format, *args)` | `None` | Print formatted output to stdout | `fmt.try_printf` |
| `println` | `fmt.println(*args)` | `None` | Print arguments to stdout followed by a newline | `fmt.try_println` |
| `sprintf` | `fmt.sprintf(format, *args)` | `string` | Return a formatted string | `fmt.try_sprintf` |

### Module `fs`

fs provides file system operations: read, write, copy, move, path manipulation

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `exists` | `exists(p)` | `bool` | Check if path exists. Alias for `path(p).exists()` | `fs.try_exists` |
| `glob` | `glob(pattern)` | `list[string]` | Find paths matching a glob pattern | `fs.try_glob` |
| `path` | `path(p)` | `Path` | Create a Path object | `fs.try_path` |
| `read_bytes` | `read_bytes(p)` | `bytes` | Read file as bytes. Alias for `path(p).read_bytes()` | `fs.try_read_bytes` |
| `read_text` | `read_text(p)` | `string` | Read file as text. Alias for `path(p).read_text()` | `fs.try_read_text` |
| `write_bytes` | `write_bytes(p, data)` | `None` | Write bytes to file. Alias for `path(p).write_bytes(data)` | `fs.try_write_bytes` |
| `write_text` | `write_text(p, content)` | `None` | Write text to file. Alias for `path(p).write_text(content)` | `fs.try_write_text` |

#### Exported Type `fs.path` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `append_bytes` | `p.append_bytes(data)` | `None` | Append bytes to file |
| `append_from` | `p.append_from(reader)` | `int` | Read from `io.reader` and append to file |
| `append_text` | `p.append_text(content)` | `None` | Append text to file |
| `chmod` | `p.chmod(mode)` | `None` | Change permissions |
| `chown` | `p.chown(uid=-1, gid=-1)` | `None` | Change file ownership |
| `clean` | `p.clean()` | `Path` | Return cleaned path (resolves `.` and `..`) |
| `copy_to` | `p.copy_to(target)` | `Path` | Copy file to target path |
| `disk_usage` | `p.disk_usage()` | `struct` | Disk space info (`total`, `used`, `free`) |
| `exists` | `p.exists()` | `bool` | Check if path exists on disk |
| `expanduser` | `p.expanduser()` | `Path` | Expand `~` to home directory |
| `get_reader` | `p.get_reader()` | `io.reader` | Open file for streaming reads |
| `get_writer` | `p.get_writer()` | `io.writer` | Open file for streaming writes (truncates file) |
| `glob` | `p.glob(pattern)` | `list[Path]` | Glob within this directory |
| `group` | `p.group()` | `string` | Get file group name |
| `hardlink_to` | `p.hardlink_to(target)` | `None` | Create hard link at this path pointing to target |
| `is_absolute` | `p.is_absolute()` | `bool` | Check if path is absolute |
| `is_dir` | `p.is_dir()` | `bool` | Check if path is a directory |
| `is_file` | `p.is_file()` | `bool` | Check if path is a regular file |
| `is_relative_to` | `p.is_relative_to(base)` | `bool` | Check if path is relative to base |
| `is_symlink` | `p.is_symlink()` | `bool` | Check if path is a symbolic link |
| `join` | `p.join(other)` | `Path` | Join with another path component |
| `listdir` | `p.listdir()` | `list[Path]` | List directory entries as Paths |
| `match` | `p.match(pattern)` | `bool` | Test against glob pattern |
| `mkdir` | `p.mkdir()` | `None` | Create directory (and parents) |
| `move_to` | `p.move_to(target)` | `Path` | Move file/directory to target |
| `name` | `name` | `string` | Filename with extension (`"report.md"`) |
| `owner` | `p.owner()` | `string` | Get file owner name |
| `parent` | `parent` | `Path` | Parent directory as a Path |
| `parts` | `parts` | `tuple` | Path components as a tuple |
| `read_bytes` | `p.read_bytes()` | `bytes` | Read file as bytes |
| `read_from` | `p.read_from(reader)` | `int` | Read from `io.reader` and write to file (truncates file) |
| `read_text` | `p.read_text()` | `string` | Read file as text |
| `readlink` | `p.readlink()` | `Path` | Read symlink target |
| `relative_to` | `p.relative_to(base)` | `Path` | Get relative path from base |
| `remove` | `p.remove()` | `None` | Remove file or directory |
| `rename` | `p.rename(target)` | `Path` | Rename/move to target |
| `resolve` | `p.resolve()` | `Path` | Resolve to absolute path |
| `stat` | `p.stat()` | `struct` | Get file metadata (`name`, `size`, `mode`, `is_dir`, `mod_time`) |
| `stem` | `stem` | `string` | Filename without extension (`"report"`) |
| `string` | `string` | `string` | Full path as string |
| `suffix` | `suffix` | `string` | File extension (`".md"`) |
| `symlink_to` | `p.symlink_to(target)` | `None` | Create symlink pointing to target |
| `touch` | `p.touch()` | `None` | Create file or update mtime |
| `truncate` | `p.truncate(size)` | `None` | Truncate file to given size |
| `try_append_bytes` | `p.try_append_bytes(data)` | `Result` | Append bytes to file Returns a Result instead of raising. |
| `try_append_from` | `p.try_append_from(reader)` | `Result` | Read from `io.reader` and append to file Returns a Result instead of raising. |
| `try_append_text` | `p.try_append_text(content)` | `Result` | Append text to file Returns a Result instead of raising. |
| `try_chmod` | `p.try_chmod(mode)` | `Result` | Change permissions Returns a Result instead of raising. |
| `try_chown` | `p.try_chown(uid=-1, gid=-1)` | `Result` | Change file ownership Returns a Result instead of raising. |
| `try_copy_to` | `p.try_copy_to(target)` | `Result` | Copy file to target path Returns a Result instead of raising. |
| `try_disk_usage` | `p.try_disk_usage()` | `Result` | Disk space info (`total`, `used`, `free`) Returns a Result instead of raising. |
| `try_exists` | `p.try_exists()` | `Result` | Check if path exists on disk Returns a Result instead of raising. |
| `try_get_reader` | `p.try_get_reader()` | `Result` | Open file for streaming reads Returns a Result instead of raising. |
| `try_get_writer` | `p.try_get_writer()` | `Result` | Open file for streaming writes (truncates file) Returns a Result instead of raising. |
| `try_glob` | `p.try_glob(pattern)` | `Result` | Glob within this directory Returns a Result instead of raising. |
| `try_group` | `p.try_group()` | `Result` | Get file group name Returns a Result instead of raising. |
| `try_hardlink_to` | `p.try_hardlink_to(target)` | `Result` | Create hard link at this path pointing to target Returns a Result instead of raising. |
| `try_is_dir` | `p.try_is_dir()` | `Result` | Check if path is a directory Returns a Result instead of raising. |
| `try_is_file` | `p.try_is_file()` | `Result` | Check if path is a regular file Returns a Result instead of raising. |
| `try_is_symlink` | `p.try_is_symlink()` | `Result` | Check if path is a symbolic link Returns a Result instead of raising. |
| `try_listdir` | `p.try_listdir()` | `Result` | List directory entries as Paths Returns a Result instead of raising. |
| `try_mkdir` | `p.try_mkdir()` | `Result` | Create directory (and parents) Returns a Result instead of raising. |
| `try_move_to` | `p.try_move_to(target)` | `Result` | Move file/directory to target Returns a Result instead of raising. |
| `try_owner` | `p.try_owner()` | `Result` | Get file owner name Returns a Result instead of raising. |
| `try_read_bytes` | `p.try_read_bytes()` | `Result` | Read file as bytes Returns a Result instead of raising. |
| `try_read_from` | `p.try_read_from(reader)` | `Result` | Read from `io.reader` and write to file (truncates file) Returns a Result instead of raising. |
| `try_read_text` | `p.try_read_text()` | `Result` | Read file as text Returns a Result instead of raising. |
| `try_readlink` | `p.try_readlink()` | `Result` | Read symlink target Returns a Result instead of raising. |
| `try_remove` | `p.try_remove()` | `Result` | Remove file or directory Returns a Result instead of raising. |
| `try_rename` | `p.try_rename(target)` | `Result` | Rename/move to target Returns a Result instead of raising. |
| `try_stat` | `p.try_stat()` | `Result` | Get file metadata (`name`, `size`, `mode`, `is_dir`, `mod_time`) Returns a Result instead of raising. |
| `try_symlink_to` | `p.try_symlink_to(target)` | `Result` | Create symlink pointing to target Returns a Result instead of raising. |
| `try_touch` | `p.try_touch()` | `Result` | Create file or update mtime Returns a Result instead of raising. |
| `try_truncate` | `p.try_truncate(size)` | `Result` | Truncate file to given size Returns a Result instead of raising. |
| `try_walk` | `p.try_walk()` | `Result` | Recursive directory traversal (Path, dirs, files) Returns a Result instead of raising. |
| `try_write_bytes` | `p.try_write_bytes(data)` | `Result` | Write bytes to file Returns a Result instead of raising. |
| `try_write_text` | `p.try_write_text(content)` | `Result` | Write text to file Returns a Result instead of raising. |
| `try_write_to` | `p.try_write_to(writer)` | `Result` | Read file and write to another `io.writer` Returns a Result instead of raising. |
| `walk` | `p.walk()` | `list[tuple]` | Recursive directory traversal (Path, dirs, files) |
| `with_name` | `p.with_name(name)` | `Path` | Replace the filename |
| `with_suffix` | `p.with_suffix(suffix)` | `Path` | Replace the extension |
| `write_bytes` | `p.write_bytes(data)` | `None` | Write bytes to file |
| `write_text` | `p.write_text(content)` | `None` | Write text to file |
| `write_to` | `p.write_to(writer)` | `int` | Read file and write to another `io.writer` |

### Module `gzip`

gzip provides compression/decompression: file, text, bytes

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bytes` | `gzip.bytes(data)` | `gzip.source` | Create a gzip source from raw bytes | `gzip.try_bytes` |
| `file` | `gzip.file(path)` | `gzip.file` | Create a gzip file handle for compress/decompress operations | `gzip.try_file` |
| `text` | `gzip.text(s)` | `gzip.source` | Create a gzip source from a string | `gzip.try_text` |

#### Exported Type `gzip.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `compress` | `compress(dest="", level=-1)` | `bytes` | Compress the data; optionally write to `dest` file. `level` sets compression level (-1 = default) |
| `decompress` | `decompress(dest="")` | `bytes` | Decompress the data; optionally write to `dest` file |
| `try_compress` | `try_compress(source, level=-1)` | `Result` | Like `compress`, returns `Result` instead of raising |
| `try_decompress` | `try_decompress(dest="")` | `Result` | Like `decompress`, returns `Result` instead of raising |

#### Exported Type `gzip.source` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `compress` | `compress(dest="", level=-1)` | `bytes` | Compress the data; optionally write to `dest` file. `level` sets compression level (-1 = default) |
| `data` | `data` | `property` | The underlying data |
| `decompress` | `decompress(dest="")` | `bytes` | Decompress the data; optionally write to `dest` file |
| `try_compress` | `try_compress(source, level=-1)` | `Result` | Like `compress`, returns `Result` instead of raising |
| `try_decompress` | `try_decompress(dest="")` | `Result` | Like `decompress`, returns `Result` instead of raising |

### Module `hash`

hash provides cryptographic hash functions: file, text, bytes

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bytes` | `hash.bytes(data)` | `hash.source` | Create a hash source from raw bytes | `hash.try_bytes` |
| `file` | `hash.file(path)` | `hash.file` | Create a hash source from a file | `hash.try_file` |
| `text` | `hash.text(s)` | `hash.source` | Create a hash source from a string | `hash.try_text` |

#### Exported Type `hash.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `md5` | `md5()` | `string` | Compute MD5 hex digest |
| `path` | `hash.file.path()` | `None` | - |
| `sha1` | `sha1()` | `string` | Compute SHA-1 hex digest |
| `sha256` | `sha256()` | `string` | Compute SHA-256 hex digest |
| `sha512` | `sha512()` | `string` | Compute SHA-512 hex digest |
| `try_md5` | `try_md5()` | `Result` | Like `md5`, returns `Result` instead of raising |
| `try_sha1` | `try_sha1()` | `Result` | Like `sha1`, returns `Result` instead of raising |
| `try_sha256` | `try_sha256()` | `Result` | Like `sha256`, returns `Result` instead of raising |
| `try_sha512` | `try_sha512()` | `Result` | Like `sha512`, returns `Result` instead of raising |

#### Exported Type `hash.source` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `data` | `hash.source.data()` | `None` | - |
| `md5` | `md5()` | `string` | Compute MD5 hex digest |
| `sha1` | `sha1()` | `string` | Compute SHA-1 hex digest |
| `sha256` | `sha256()` | `string` | Compute SHA-256 hex digest |
| `sha512` | `sha512()` | `string` | Compute SHA-512 hex digest |
| `try_md5` | `try_md5()` | `Result` | Like `md5`, returns `Result` instead of raising |
| `try_sha1` | `try_sha1()` | `Result` | Like `sha1`, returns `Result` instead of raising |
| `try_sha256` | `try_sha256()` | `Result` | Like `sha256`, returns `Result` instead of raising |
| `try_sha512` | `try_sha512()` | `Result` | Like `sha512`, returns `Result` instead of raising |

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

### Module `io`

io provides interactive I/O: confirm, prompt

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `confirm` | `io.confirm(msg, default=False)` | `bool` | Prompt the user for a yes/no confirmation | `io.try_confirm` |
| `prompt` | `io.prompt(msg, default="", secret=False)` | `string` | Prompt the user for text input. Set `secret=True` to hide input (e.g. passwords) | `io.try_prompt` |

#### Exported Type `io.reader` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `bytes` | `bytes()` | `bytes` | Buffers all remaining content of the stream into host memory, returns it as a single `bytes` object, and automatically closes the stream |
| `close` | `close()` | `None` | Closes the underlying stream, releasing the OS resource |
| `get_text` | `io.reader.get_text()` | `None` | - |
| `lines` | `lines()` | `iterator` | Returns a Starlark iterator yielding lines of text sequentially (trailing newlines are kept) |
| `read` | `read(count)` | `bytes` | Reads up to `count` bytes from the stream, returning them as a `bytes` object (empty on EOF) |
| `text` | `io.reader.text()` | `None` | - |

#### Exported Type `io.writer` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `close` | `close()` | `None` | Closes the underlying stream, releasing the OS resource |
| `write` | `write(data)` | `int` | Writes data to the stream. Accepts a `string`, `bytes`, or another `io.reader` (which automatically pipes the reader's content into the writer and closes the reader on completion) |

### Module `json`

json provides JSON file reading/writing: file, from

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `decode` | `json.decode(string)` | `any` | Decode a JSON string to a value | `json.try_decode` |
| `encode` | `json.encode(value)` | `string` | Encode a value to a JSON string | `json.try_encode` |
| `file` | `json.file(path)` | `json.file` | Create a file object for reading JSON | `json.try_file` |
| `source` | `json.source(data)` | `json.writer` | Create a writer object from data | `json.try_source` |

#### Exported Type `json.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `decode` | `f.decode()` | `any` | Decode the entire file |
| `path` | `f.path` | `string` | The file path |
| `try_decode` | `f.try_decode()` | `Result` | Decode the file, returning a Result |

#### Exported Type `json.writer` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `data` | `w.data` | `any` | The underlying data |
| `encode` | `w.encode(indent="", prefix="")` | `string` | Encode data to JSON string |
| `try_encode` | `w.try_encode(indent="", prefix="")` | `Result` | Encode data to JSON string Returns a Result instead of raising. |
| `try_write_file` | `w.try_write_file(path, indent="", prefix="")` | `Result` | Write JSON to a file, returning a Result |
| `write_file` | `w.write_file(path, indent="", prefix="")` | `None` | Write JSON to a file |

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

### Module `log`

log provides structured logging: debug, info, warn, error, set_level, set_format, set_output, logger

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `debug` | `log.debug(msg, attrs={})` | `None` | Log a debug message with optional attributes | `log.try_debug` |
| `error` | `log.error(msg, attrs={})` | `None` | Log an error message with optional attributes | `log.try_error` |
| `info` | `log.info(msg, attrs={})` | `None` | Log an info message with optional attributes | `log.try_info` |
| `logger` | `log.logger(level="info", format="text", output="stderr")` | `Logger` | Create a new independent logger | `log.try_logger` |
| `set_format` | `log.set_format(format)` | `None` | Set the module-level log format (`"text"` or `"json"`) | `log.try_set_format` |
| `set_level` | `log.set_level(level)` | `None` | Set the module-level log level (`"debug"`, `"info"`, `"warn"`, `"error"`) | `log.try_set_level` |
| `set_output` | `log.set_output(output)` | `None` | Set the module-level output (`"stderr"` or `"stdout"`) | `log.try_set_output` |
| `warn` | `log.warn(msg, attrs={})` | `None` | Log a warning message with optional attributes | `log.try_warn` |

#### Exported Type `log.logger` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `attrs` | `attrs(dict)` | `Logger` | Return a new logger with additional default attributes |
| `debug` | `debug(msg, attrs={})` | `None` | Log a debug message |
| `error` | `error(msg, attrs={})` | `None` | Log an error message |
| `format` | `format` | `string` | Current format (`"text"` or `"json"`) |
| `group` | `group(name)` | `Logger` | Return a new logger with nested attribute grouping namespace |
| `info` | `info(msg, attrs={})` | `None` | Log an info message |
| `level` | `level` | `string` | Current log level |
| `output` | `output` | `string` | Current output target |
| `try_attrs` | `try_attrs(dict)` | `Result` | Return a new logger with additional default attributes Returns a Result instead of raising. |
| `try_debug` | `try_debug(msg, attrs={})` | `Result` | Log a debug message Returns a Result instead of raising. |
| `try_error` | `try_error(msg, attrs={})` | `Result` | Log an error message Returns a Result instead of raising. |
| `try_group` | `try_group(name)` | `Result` | Return a new logger with nested attribute grouping namespace Returns a Result instead of raising. |
| `try_info` | `try_info(msg, attrs={})` | `Result` | Log an info message Returns a Result instead of raising. |
| `try_warn` | `try_warn(msg, attrs={})` | `Result` | Log a warning message Returns a Result instead of raising. |
| `warn` | `warn(msg, attrs={})` | `None` | Log a warning message |

### Module `mcp`

mcp provides Model Context Protocol server + client

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `connect` | `mcp.connect(transport, timeout=)` | `mcp.client` | Connect to a remote MCP server | `mcp.try_connect` |
| `serve` | `mcp.serve(name=, tools=, resources=, prompts=, port=, host=, path=, tls_cert=, tls_key=, version=)` | `None` | Start a blocking MCP server (stdio or HTTP) | `mcp.try_serve` |

#### Exported Type `mcp.client` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `call` | `mcp.client.call(name, **kwargs)` | `mcp.result` | Explicit tool call. Required for tools with hyphens or other non-identifier characters in their names |
| `close` | `mcp.client.close()` | `None` | Shut down the session and subprocess (if any). Also auto-run at garbage collection, though explicit close is recommended |
| `tools` | `mcp.client.tools` | `mcp.tools` | Dynamic namespace and iterable of remote tools (`client.tools.tool_name(**kwargs)`). Only identifier-safe names are attribute-accessible |

#### Exported Type `mcp.client_tool` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `description` | `mcp.client_tool.description` | `string` | The tool's description as reported by the server (may be empty) |
| `name` | `mcp.client_tool.name` | `string` | The tool's name as reported by the server |

#### Exported Type `mcp.result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `content` | `mcp.result.content` | `list` | Full list of content items; see content shapes below |
| `is_error` | `mcp.result.is_error` | `bool` | `True` if the remote tool reported an error |
| `text` | `mcp.result.text` | `string` | Concatenated text content across all text content items |

### Module `os`

os provides operating system operations: env, cwd, exec, which, user info

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bash` | `os.bash(...)` | `Shell` | Construct `/bin/bash` shell (`flag="-c"`) | `os.try_bash` |
| `chdir` | `os.chdir(path)` | `None` | Change current working directory | `os.try_chdir` |
| `cmdexe` | `os.cmdexe(...)` | `Shell` | Construct Windows `cmd.exe` shell (`flag="/c"`) | `os.try_cmdexe` |
| `cwd` | `os.cwd()` | `string` | Get current working directory | `os.try_cwd` |
| `env` | `os.env(name, default="")` | `string` | Get environment variable, with optional default | `os.try_env` |
| `exec` | `os.exec(cmd, args=[], env=None, cwd=None, timeout="60s", userid=None, groupid=None, input=None, output=None)` | `string` | Execute a binary directly (returns stdout) | `os.try_exec` |
| `exit` | `os.exit(code=0)` | `None` | Exit the process with the given code | `os.try_exit` |
| `groupid` | `os.groupid()` | `string` | Get current group ID | `os.try_groupid` |
| `home` | `os.home()` | `string` | Get home directory path | `os.try_home` |
| `hostname` | `os.hostname()` | `string` | Get system hostname | `os.try_hostname` |
| `pid` | `os.pid()` | `int` | Get current process ID | `os.try_pid` |
| `powershell` | `os.powershell(...)` | `Shell` | Construct PowerShell shell (`flag="-Command"`, resolves `pwsh` or `powershell.exe`) | `os.try_powershell` |
| `ppid` | `os.ppid()` | `int` | Get parent process ID | `os.try_ppid` |
| `setenv` | `os.setenv(name, value)` | `None` | Set environment variable | `os.try_setenv` |
| `sh` | `os.sh(...)` | `Shell` | Construct `/bin/sh` shell (`flag="-c"`) | `os.try_sh` |
| `shell` | `os.shell(command=None, flag=None, cwd=None, env=None, timeout="60s", userid=None, groupid=None)` | `Shell` | Construct a configured shell execution object | `os.try_shell` |
| `temp_dir` | `os.temp_dir()` | `string` | Get default temporary directory path (`/tmp` on POSIX, `%TEMP%` on Windows) | `os.try_temp_dir` |
| `userid` | `os.userid()` | `string` | Get current user ID | `os.try_userid` |
| `username` | `os.username()` | `string` | Get current username | `os.try_username` |
| `which` | `os.which(name)` | `string/None` | Find executable on PATH | `os.try_which` |
| `zsh` | `os.zsh(...)` | `Shell` | Construct `/bin/zsh` shell (`flag="-c"`) | `os.try_zsh` |

#### Exported Type `os.exec_result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `code` | `code` | `int` | Exit code (0 = success) |
| `err` | `os.exec_result.err()` | `None` | - |
| `error` | `error` | `string` | Error message on failure; empty string when `ok` is `True` |
| `ok` | `ok` | `bool` | `True` if exit code is 0 |
| `stderr` | `stderr` | `string` | Standard error of the command |
| `stdout` | `stdout` | `string` | Standard output of the command |

#### Exported Type `os.shell` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `command` | `command` | `string` | Shell executable path or binary name |
| `cwd` | `cwd` | `string` | Bound working directory (`""` if unset) |
| `exec` | `sh.exec(script, cwd=None, env=None, timeout=None, userid=None, groupid=None, input=None, output=None)` | `string` | Execute script via shell; returns stdout. Raises error on non-zero exit. |
| `flag` | `flag` | `string` | Flag passed before the script argument (`-c`, `/c`, `-Command`) |
| `timeout` | `timeout` | `string` | Bound execution timeout string |
| `try_exec` | `sh.try_exec(script, cwd=None, env=None, timeout=None, userid=None, groupid=None, input=None, output=None)` | `ExecResult` | Execute script via shell; returns `ExecResult`. |

### Module `regexp`

regexp provides regular expression functions: match, find, find_all, replace, split, compile

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `compile` | `regexp.compile(pattern, flags="")` | `Pattern` | Compile a pattern for repeated use | `regexp.try_compile` |
| `find` | `regexp.find(pattern, s)` | `Match / None` | Find the first match, or `None` | `regexp.try_find` |
| `find_all` | `regexp.find_all(pattern, s, n=-1)` | `list[Match]` | Find all matches; `n` limits the count (-1 = all) | `regexp.try_find_all` |
| `match` | `regexp.match(pattern, s)` | `bool` | Test if `pattern` matches anywhere in `s` | `regexp.try_match` |
| `replace` | `regexp.replace(pattern, s, repl)` | `string` | Replace all matches of `pattern` in `s` with `repl` | `regexp.try_replace` |
| `split` | `regexp.split(pattern, s, n=-1)` | `list` | Split `s` by `pattern`; `n` limits the number of splits (-1 = all) | `regexp.try_split` |

#### Exported Type `regexp.match` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `end` | `end` | `int` | End index of the match |
| `group` | `group(n=0, name="")` | `string` | Get a group by index or name |
| `groups` | `groups` | `tuple` | Captured groups |
| `start` | `start` | `int` | Start index of the match |
| `text` | `text` | `string` | The matched text |

#### Exported Type `regexp.pattern` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `find` | `find(s)` | `Match / None` | Find the first match |
| `find_all` | `find_all(s, n=-1)` | `list[Match]` | Find all matches |
| `group_count` | `regexp.pattern.group_count()` | `None` | - |
| `group_names` | `regexp.pattern.group_names()` | `None` | - |
| `match` | `match(s)` | `bool` | Test if this pattern matches anywhere in `s` |
| `pattern` | `regexp.pattern.pattern()` | `None` | - |
| `replace` | `replace(s, repl)` | `string` | Replace all matches in `s` |
| `split` | `split(s, n=-1)` | `list` | Split `s` by this pattern |
| `try_find` | `try_find(s)` | `Result` | Find the first match Returns a Result instead of raising. |
| `try_find_all` | `try_find_all(s, n=-1)` | `Result` | Find all matches Returns a Result instead of raising. |
| `try_match` | `try_match(s)` | `Result` | Test if this pattern matches anywhere in `s` Returns a Result instead of raising. |
| `try_replace` | `try_replace(s, repl)` | `Result` | Replace all matches in `s` Returns a Result instead of raising. |
| `try_split` | `try_split(s, n=-1)` | `Result` | Split `s` by this pattern Returns a Result instead of raising. |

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

### Module `runtime`

runtime provides platform and runtime information: platform, arch, cpu_count, uname

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `arch` | `runtime.arch()` | `string` | CPU architecture (e.g. `"amd64"`, `"arm64"`) | `runtime.try_arch` |
| `cpu_count` | `runtime.cpu_count()` | `int` | Number of logical CPUs | `runtime.try_cpu_count` |
| `go_version` | `runtime.go_version()` | `string` | Go runtime version | `runtime.try_go_version` |
| `platform` | `runtime.platform()` | `string` | Operating system name (e.g. `"linux"`, `"darwin"`, `"windows"`) | `runtime.try_platform` |
| `uname` | `runtime.uname()` | `struct` | System information struct with fields: `system`, `node`, `release`, `version`, `machine` | `runtime.try_uname` |
| `version` | `runtime.version()` | `string` | Starkite version string | `runtime.try_version` |

### Module `sandbox`

sandbox provides programmatic execution isolation and container/native sandboxing

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `config` | `sandbox.config(driver="default", image="", network="none", mounts=[], memory="512MB", cpus=2.0, pids=100, timeout="30s", env=[], cwd="", runtime="", no_exec=False, allowed_exec_paths=[])` | `sandbox.sandbox` | Configure an isolated execution sandbox environment | `sandbox.try_config` |
| `default_driver` | `sandbox.default_driver()` | `string` | Return the resolved default sandbox driver name for the host platform | `sandbox.try_default_driver` |
| `list_drivers` | `sandbox.list_drivers()` | `list[string]` | List available sandbox driver names registered in the runtime | `sandbox.try_list_drivers` |
| `run_script` | `sandbox.run_script(path, config=None, vars=None)` | `sandbox.exec_result` | Execute a child Starlark script inside an isolated sandbox with optional var injection | `sandbox.try_run_script` |

#### Exported Type `sandbox.exec_result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `code` | `sandbox.exec_result.code` | `int` | Alias for `exit_code` |
| `duration` | `sandbox.exec_result.duration` | `string` | Execution duration string |
| `duration_seconds` | `sandbox.exec_result.duration_seconds` | `float` | Execution duration in floating-point seconds |
| `error` | `sandbox.exec_result.error` | `string` | Launch/policy error message, or trimmed stderr on non-zero exit |
| `exit_code` | `sandbox.exec_result.exit_code` | `int` | Process exit code (`-1` when the sandbox failed before exit) |
| `killed_by_oom` | `sandbox.exec_result.killed_by_oom` | `bool` | `True` if terminated by memory cgroup / OOM limit |
| `ok` | `sandbox.exec_result.ok` | `bool` | `True` when the process exited with code `0` and no runtime error |
| `stderr` | `sandbox.exec_result.stderr` | `string` | Captured standard error |
| `stdout` | `sandbox.exec_result.stdout` | `string` | Captured standard output |
| `timed_out` | `sandbox.exec_result.timed_out` | `bool` | `True` if terminated after exceeding the configured timeout |

#### Exported Type `sandbox.sandbox` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `allowed_exec_paths` | `sandbox.sandbox.allowed_exec_paths` | `list[string]` | Allowed executable paths configured on the sandbox |
| `cpus` | `sandbox.sandbox.cpus` | `float` | Maximum CPU quota |
| `cwd` | `sandbox.sandbox.cwd` | `string` | Working directory configured for child executions |
| `driver` | `sandbox.sandbox.driver` | `string` | Resolved driver name |
| `exec` | `sandbox.sandbox.exec(cmd, args=[], env=None, timeout=None, cwd=None)` | `sandbox.exec_result` | Execute a command inside the configured sandbox (`try_exec` returns `Result`) |
| `image` | `sandbox.sandbox.image` | `string` | Container image reference (when using container drivers) |
| `memory` | `sandbox.sandbox.memory` | `int` | Memory ceiling in megabytes (`0` when unset) |
| `network` | `sandbox.sandbox.network` | `string` | Network mode (`"none"`, `"loopback"`, or `"host"`) |
| `no_exec` | `sandbox.sandbox.no_exec` | `bool` | Whether child process execution is disabled |
| `timeout` | `sandbox.sandbox.timeout` | `string` | Execution timeout formatted as a Go duration string |
| `try_exec` | `sandbox.sandbox.try_exec(cmd, args=[], env=None, timeout=None, cwd=None)` | `Result` | Execute a command inside the configured sandbox (`try_exec` returns `Result`) Returns a Result instead of raising. |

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

### Module `strings`

strings provides unique string functions: ljust, rjust, center, cut, equal, has_any, quote, unquote

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `center` | `strings.center(s, width, fillchar=" ")` | `string` | Center `s` in a field of `width`, padding with `fillchar` | `strings.try_center` |
| `cut` | `strings.cut(s, sep)` | `tuple` | Cut `s` at the first occurrence of `sep`, returning `(before, after, found)` | `strings.try_cut` |
| `equal` | `strings.equal(s, t)` | `bool` | Case-insensitive string equality | `strings.try_equal` |
| `has_any` | `strings.has_any(s, chars)` | `bool` | Return `True` if `s` contains any character in `chars` | `strings.try_has_any` |
| `ljust` | `strings.ljust(s, width, fillchar=" ")` | `string` | Left-justify `s` in a field of `width`, padding with `fillchar` | `strings.try_ljust` |
| `quote` | `strings.quote(s)` | `string` | Add quoting to `s` (Go-style quoted string) | `strings.try_quote` |
| `rjust` | `strings.rjust(s, width, fillchar=" ")` | `string` | Right-justify `s` in a field of `width`, padding with `fillchar` | `strings.try_rjust` |
| `unquote` | `strings.unquote(s)` | `string` | Remove quoting from `s` | `strings.try_unquote` |

#### Exported Type `strings.cut_result` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `after` | `strings.cut_result.after()` | `None` | - |
| `before` | `strings.cut_result.before()` | `None` | - |
| `found` | `strings.cut_result.found()` | `None` | - |

### Module `table`

table provides table formatting: new, print

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `new` | `table.new(headers)` | `TableValue` | Create a new table with the given column headers | `table.try_new` |
| `print` | `table.print(tbl)` | `None` | Print a table to stdout | `table.try_print` |

#### Exported Type `table.table` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `add_row` | `add_row(*values)` | `None` | Add a row of values to the table |
| `render` | `render()` | `string` | Render the table as a string |
| `row_count` | `row_count` | `int` | Number of rows in the table |
| `try_add_row` | `try_add_row(*values)` | `Result` | Add a row of values to the table Returns a Result instead of raising. |
| `try_render` | `try_render()` | `Result` | Render the table as a string Returns a Result instead of raising. |

### Module `template`

template provides text/template rendering: text, file, bytes, render

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `bytes` | `template.bytes(data, delims=())` | `template` | Create a template from raw bytes | `template.try_bytes` |
| `file` | `template.file(path, delims=())` | `template` | Create a template from a file | `template.try_file` |
| `render` | `template.render(template_str, data)` | `string` | Render a template string with `data` in one call | `template.try_render` |
| `text` | `template.text(template_str, delims=())` | `template` | Create a template from a string | `template.try_text` |

#### Exported Type `template.template` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `render` | `render(data, missing_key="default")` | `string` | Render the template with `data`. `missing_key` controls behavior for missing keys: `"default"`, `"zero"`, `"error"` |
| `source` | `source` | `property` | The raw template source string |
| `try_render` | `try_render(data, missing_key="default")` | `Result` | Like `render`, returns `Result` instead of raising |

### Module `test`

test provides test utilities: skip, fail, assert helpers

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `assert` | `test.assert(condition, msg?, *args)` | `None` | Assert that `condition` is truthy | `test.try_assert` |
| `assert_contains` | `test.assert_contains(haystack, needle, msg?)` | `None` | Assert that `haystack` contains `needle` | `test.try_assert_contains` |
| `assert_equal` | `test.assert_equal(actual, expected, msg?)` | `None` | Assert that `actual == expected` | `test.try_assert_equal` |
| `assert_false` | `test.assert_false(value, msg?)` | `None` | Assert that `value` is `False` | `test.try_assert_false` |
| `assert_not_equal` | `test.assert_not_equal(actual, unexpected, msg?)` | `None` | Assert that `actual != unexpected` | `test.try_assert_not_equal` |
| `assert_true` | `test.assert_true(value, msg?)` | `None` | Assert that `value` is `True` | `test.try_assert_true` |
| `fail` | `test.fail(msg)` | `None` | Fail the current test with a message | `test.try_fail` |
| `skip` | `test.skip(reason?)` | `None` | Skip the current test with an optional reason | `test.try_skip` |

### Module `time`

time provides time functions: now, sleep, parse, format, duration

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `DateOnly` | `time.DateOnly` | `None` | Date-only layout | - |
| `DateTime` | `time.DateTime` | `None` | Date and time layout | - |
| `Kitchen` | `time.Kitchen` | `None` | Kitchen time layout | - |
| `RFC1123` | `time.RFC1123` | `None` | RFC 1123 layout | - |
| `RFC1123Z` | `time.RFC1123Z()` | `None` | - | - |
| `RFC3339` | `time.RFC3339` | `None` | RFC 3339 layout | - |
| `RFC3339Nano` | `time.RFC3339Nano` | `None` | RFC 3339 with nanoseconds | - |
| `RFC822` | `time.RFC822` | `None` | RFC 822 layout | - |
| `RFC822Z` | `time.RFC822Z()` | `None` | - | - |
| `RFC850` | `time.RFC850()` | `None` | - | - |
| `Stamp` | `time.Stamp()` | `None` | - | - |
| `TimeOnly` | `time.TimeOnly` | `None` | Time-only layout | - |
| `duration` | `time.duration(value)` | `DurationValue` | Parse a duration string (e.g. `"1h30m"`, `"500ms"`) | `time.try_duration` |
| `format` | `time.format(time, layout)` | `string` | Format a `TimeValue` using the given layout | `time.try_format` |
| `now` | `time.now()` | `TimeValue` | Get the current time | `time.try_now` |
| `parse` | `time.parse(layout, value)` | `TimeValue` | Parse a time string using the given layout | `time.try_parse` |
| `since` | `time.since(time)` | `DurationValue` | Duration elapsed since `time` | `time.try_since` |
| `sleep` | `time.sleep(duration)` | `None` | Sleep for the given duration (e.g. `"5s"`, `"100ms"`) | `time.try_sleep` |
| `until` | `time.until(time)` | `DurationValue` | Duration remaining until `time` | `time.try_until` |

#### Exported Type `time.duration` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `hours` | `time.duration.hours()` | `None` | - |
| `milliseconds` | `time.duration.milliseconds()` | `None` | - |
| `minutes` | `time.duration.minutes()` | `None` | - |
| `nanoseconds` | `time.duration.nanoseconds()` | `None` | - |
| `seconds` | `time.duration.seconds()` | `None` | - |
| `string` | `string(format="")` | `string` | Format as string; default is RFC 3339. Accepts format presets, strftime, or Go layouts |
| `try_string` | `try_string(format="")` | `Result` | Format as string; default is RFC 3339. Accepts format presets, strftime, or Go layouts Returns a Result instead of raising. |

#### Exported Type `time.time` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `add` | `add(duration)` | `TimeValue` | Add a duration, returning a new time |
| `day` | `day` | `int` | Day of the month |
| `hour` | `hour` | `int` | Hour (0-23) |
| `minute` | `minute` | `int` | Minute (0-59) |
| `month` | `month` | `int` | Month (1-12) |
| `nanosecond` | `time.time.nanosecond()` | `None` | - |
| `second` | `second` | `int` | Second (0-59) |
| `string` | `string(format="")` | `string` | Format as string; default is RFC 3339. Accepts format presets, strftime, or Go layouts |
| `sub` | `sub(time)` | `DurationValue` | Subtract another time, returning a duration |
| `try_add` | `try_add(duration)` | `Result` | Add a duration, returning a new time Returns a Result instead of raising. |
| `try_string` | `try_string(format="")` | `Result` | Format as string; default is RFC 3339. Accepts format presets, strftime, or Go layouts Returns a Result instead of raising. |
| `try_sub` | `try_sub(time)` | `Result` | Subtract another time, returning a duration Returns a Result instead of raising. |
| `unix` | `unix` | `int` | Unix timestamp in seconds |
| `unix_milli` | `time.time.unix_milli()` | `None` | - |
| `unix_nano` | `unix_nano` | `int` | Unix timestamp in nanoseconds |
| `utc` | `time.time.utc()` | `None` | - |
| `weekday` | `weekday` | `int` | Day of the week (0 = Sunday) |
| `year` | `year` | `int` | Year |

### Module `uuid`

uuid provides UUID generation: v4

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `v4` | `uuid.v4()` | `string` | Generate a random UUID v4 | `uuid.try_v4` |

### Module `vars`

vars provides variable access: var_str(name, default) reads from the VarStore

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `var_bool` | `vars.var_bool(name, default=False)` | `bool` | Get a boolean variable | `vars.try_var_bool` |
| `var_dict` | `vars.var_dict(name, default={})` | `dict` | Get a dict variable | `vars.try_var_dict` |
| `var_float` | `vars.var_float(name, default=0.0)` | `float` | Get a float variable | `vars.try_var_float` |
| `var_int` | `vars.var_int(name, default=0)` | `int` | Get an integer variable | `vars.try_var_int` |
| `var_list` | `vars.var_list(name, default=[])` | `list` | Get a list variable | `vars.try_var_list` |
| `var_names` | `vars.var_names()` | `list` | List all defined variable names | `vars.try_var_names` |
| `var_str` | `vars.var_str(name, default="")` | `string` | Get a string variable | `vars.try_var_str` |

### Module `yaml`

yaml provides YAML file reading/writing: file, from

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `decode` | `yaml.decode(string)` | `any` | Decode a YAML string to a value | `yaml.try_decode` |
| `decode_all` | `yaml.decode_all(string)` | `list` | Decode a multi-document YAML string to a list of values | `yaml.try_decode_all` |
| `encode` | `yaml.encode(value)` | `string` | Encode a value to a YAML string | `yaml.try_encode` |
| `encode_all` | `yaml.encode_all(list)` | `string` | Encode a list of values to a multi-document YAML string | `yaml.try_encode_all` |
| `file` | `yaml.file(path)` | `yaml.file` | Create a file object for reading YAML | `yaml.try_file` |
| `merge` | `yaml.merge(base, *patches, list_mode="replace", list_key="")` | `dict` | Recursively deep-merge mappings (dict, YAML string, or `yaml.file`) using RFC 7396 semantics (`None` deletes keys). `list_mode`: `"replace"`, `"append"`, or `"by_key"` (requires `list_key`) | `yaml.try_merge` |
| `source` | `yaml.source(data)` | `yaml.writer` | Create a writer object from data | `yaml.try_source` |

#### Exported Type `yaml.file` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `decode` | `f.decode()` | `any` | Decode the first (or only) document |
| `decode_all` | `f.decode_all()` | `list` | Decode all documents in the file |
| `path` | `f.path` | `string` | The file path |
| `try_decode` | `f.try_decode()` | `Result` | Decode the file, returning a Result |
| `try_decode_all` | `f.try_decode_all()` | `Result` | Decode all documents, returning a Result |

#### Exported Type `yaml.writer` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `data` | `w.data` | `any` | The underlying data |
| `try_write_file` | `w.try_write_file(path)` | `Result` | Write YAML to a file, returning a Result |
| `write_file` | `w.write_file(path)` | `None` | Write YAML to a file |

### Module `zip`

zip provides ZIP archive operations: file

| Member | Signature | Returns | Description | Safe Variant |
|---|---|---|---|---|
| `file` | `zip.file(path)` | `zip.archive` | Open or create a ZIP archive at the given path | `zip.try_file` |

#### Exported Type `zip.archive` Methods

| Method | Signature | Returns | Description |
|---|---|---|---|
| `namelist` | `namelist(match="")` | `list` | List entry names in the archive; optionally filter with a glob `match` pattern |
| `read` | `read(name)` | `bytes` | Read a single entry by name |
| `read_all` | `read_all(match="", files=[])` | `dict` | Read multiple entries; filter by glob `match` or explicit `files` list. Returns `{name: bytes}` |
| `try_namelist` | `try_namelist(match="")` | `Result` | Like `namelist`, returns `Result` instead of raising |
| `try_read` | `try_read(name)` | `Result` | Like `read`, returns `Result` instead of raising |
| `try_read_all` | `try_read_all(match="", files=[])` | `Result` | Like `read_all`, returns `Result` instead of raising |
| `try_write` | `try_write(source, name="")` | `Result` | Like `write`, returns `Result` instead of raising |
| `try_write_all` | `try_write_all(match="", files=[], base_dir="", level=-1)` | `Result` | Like `write_all`, returns `Result` instead of raising |
| `write` | `write(source, name="")` | `None` | Add a file to the archive. Uses `source` filename if `name` is omitted |
| `write_all` | `write_all(match="", files=[], base_dir="", level=-1)` | `None` | Add multiple files; filter by glob `match` or explicit `files` list. `base_dir` sets the root for relative paths. `level` sets compression level |

