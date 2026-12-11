---
title: "sandbox"
description: "Programmatic child sandboxes and non-escalating script isolation"
weight: 11
keywords: [sandbox, containment, isolation, landlock, seatbelt, gvisor, driver, exec]
---

The `sandbox` module configures isolated child sandboxes and runs commands or child Starlark scripts with strict non-escalation guarantees.

## Module Functions

| Function | Returns | Description |
|----------|---------|-------------|
| `sandbox.config(driver="default", image="", network="none", mounts=[], memory="512MB", cpus=2.0, pids=100, timeout="30s", env=[], cwd="", runtime="", no_exec=False, allowed_exec_paths=[])` | `sandbox.sandbox` | Configure an isolated execution sandbox environment |
| `sandbox.run_script(path, config=None, vars=None)` | `sandbox.exec_result` | Execute a child Starlark script inside an isolated sandbox with optional var injection |
| `sandbox.list_drivers()` | `list[string]` | List available sandbox driver names registered in the runtime |
| `sandbox.default_driver()` | `string` | Return the resolved default sandbox driver name for the host platform |

Every module function also exposes a `try_` variant returning a `Result`.

## Usage Example

```python
box = sandbox.config(
    driver="default",
    network="none",
    mounts=["tmpfs:/tmp"],
    timeout="10s",
)
res = box.exec("/bin/echo", ["hello"])
if res.ok:
    print(res.stdout)
```

## `sandbox.sandbox`

Returned by `sandbox.config()`.

### Properties

| Property | Type | Description |
|----------|------|-------------|
| `sandbox.sandbox.allowed_exec_paths` | `list[string]` | Allowed executable paths configured on the sandbox |
| `sandbox.sandbox.cpus` | `float` | Maximum CPU quota |
| `sandbox.sandbox.cwd` | `string` | Working directory configured for child executions |
| `sandbox.sandbox.driver` | `string` | Resolved driver name |
| `sandbox.sandbox.image` | `string` | Container image reference (when using container drivers) |
| `sandbox.sandbox.memory` | `int` | Memory ceiling in megabytes (`0` when unset) |
| `sandbox.sandbox.network` | `string` | Network mode (`"none"`, `"loopback"`, or `"host"`) |
| `sandbox.sandbox.no_exec` | `bool` | Whether child process execution is disabled |
| `sandbox.sandbox.timeout` | `string` | Execution timeout formatted as a Go duration string |

### Methods

| Method | Returns | Description |
|--------|---------|-------------|
| `sandbox.sandbox.exec(cmd, args=[], env=None, timeout=None, cwd=None)` | `sandbox.exec_result` | Execute a command inside the configured sandbox (`try_exec` returns `Result`) |

## `sandbox.exec_result`

Returned by `sandbox.sandbox.exec()` and `sandbox.run_script()`. Truthy when `exit_code == 0` and no launch or timeout error occurred.

### Properties

| Property | Type | Description |
|----------|------|-------------|
| `sandbox.exec_result.ok` | `bool` | `True` when the process exited with code `0` and no runtime error |
| `sandbox.exec_result.exit_code` | `int` | Process exit code (`-1` when the sandbox failed before exit) |
| `sandbox.exec_result.code` | `int` | Alias for `exit_code` |
| `sandbox.exec_result.stdout` | `string` | Captured standard output |
| `sandbox.exec_result.stderr` | `string` | Captured standard error |
| `sandbox.exec_result.error` | `string` | Launch/policy error message, or trimmed stderr on non-zero exit |
| `sandbox.exec_result.duration` | `string` | Execution duration string |
| `sandbox.exec_result.duration_seconds` | `float` | Execution duration in floating-point seconds |
| `sandbox.exec_result.killed_by_oom` | `bool` | `True` if terminated by memory cgroup / OOM limit |
| `sandbox.exec_result.timed_out` | `bool` | `True` if terminated after exceeding the configured timeout |
