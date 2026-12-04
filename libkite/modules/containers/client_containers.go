package containers

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/project-starkite/starkite/libkite"
	iomods "github.com/project-starkite/starkite/libkite/modules/io"
	"go.starlark.net/starlark"
)

// createFn implements client.create(image, name="", command=None, ports=None, volumes=None, env=None, network=None, cpu=None, memory=None, auto_remove=False) -> AttrDict
func (c *Client) createFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		image      string
		name       string
		commandVal starlark.Value
		portsVal   starlark.Value
		volumesVal starlark.Value
		envVal     starlark.Value
		network    string
		cpuVal     starlark.Value
		memoryVal  starlark.Value
		autoRemove bool
	)

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"image", &image,
		"name?", &name,
		"command?", &commandVal,
		"ports?", &portsVal,
		"volumes?", &volumesVal,
		"env?", &envVal,
		"network?", &network,
		"cpu?", &cpuVal,
		"memory?", &memoryVal,
		"auto_remove?", &autoRemove,
	); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "create", image); err != nil {
		return nil, err
	}

	cfg, err := c.buildContainerConfig(thread, image, commandVal, portsVal, volumesVal, envVal, network, cpuVal, memoryVal, autoRemove)
	if err != nil {
		return nil, err
	}

	if c.isDryRun() {
		return newContainerAttrDict("dry-run", name, image, "created", nil), nil
	}

	ctx := c.getContext(thread)
	resp, err := c.engine.CreateContainer(ctx, name, cfg)
	if err != nil {
		return nil, err
	}

	return newContainerAttrDict(resp.ID, name, image, "created", nil), nil
}

// runFn implements client.run(image, name="", command=None, ports=None, volumes=None, env=None, detach=True, network=None, cpu=None, memory=None, auto_remove=False) -> AttrDict
func (c *Client) runFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		image      string
		name       string
		commandVal starlark.Value
		portsVal   starlark.Value
		volumesVal starlark.Value
		envVal     starlark.Value
		detach     = true
		network    string
		cpuVal     starlark.Value
		memoryVal  starlark.Value
		autoRemove bool
	)

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"image", &image,
		"name?", &name,
		"command?", &commandVal,
		"ports?", &portsVal,
		"volumes?", &volumesVal,
		"env?", &envVal,
		"detach?", &detach,
		"network?", &network,
		"cpu?", &cpuVal,
		"memory?", &memoryVal,
		"auto_remove?", &autoRemove,
	); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "run", image); err != nil {
		return nil, err
	}

	cfg, err := c.buildContainerConfig(thread, image, commandVal, portsVal, volumesVal, envVal, network, cpuVal, memoryVal, autoRemove)
	if err != nil {
		return nil, err
	}

	if c.isDryRun() {
		return newContainerAttrDict("dry-run", name, image, "running", nil), nil
	}

	ctx := c.getContext(thread)
	resp, err := c.engine.CreateContainer(ctx, name, cfg)
	if err != nil {
		return nil, err
	}

	if err := c.engine.StartContainer(ctx, resp.ID); err != nil {
		return nil, fmt.Errorf("containers: failed to start container %s: %w", resp.ID, err)
	}
	status := "running"

	if !detach {
		exitCode, err := c.engine.WaitContainer(ctx, resp.ID, "not-running")
		if err != nil {
			return nil, err
		}
		if exitCode == 0 {
			status = "exited"
		} else {
			status = fmt.Sprintf("exited (%d)", exitCode)
		}
	}

	var ports map[string]any
	inspectData, err := c.engine.InspectContainer(ctx, resp.ID)
	if err == nil {
		if netSettings, ok := inspectData["NetworkSettings"].(map[string]any); ok {
			ports, _ = netSettings["Ports"].(map[string]any)
		}
		if state, ok := inspectData["State"].(map[string]any); ok {
			if st, ok := state["Status"].(string); ok && st != "" {
				status = st
			}
		}
		if n, ok := inspectData["Name"].(string); ok && n != "" {
			name = strings.TrimPrefix(n, "/")
		}
	}

	return newContainerAttrDict(resp.ID, name, image, status, ports), nil
}

// getFn implements client.get(id) -> AttrDict
func (c *Client) getFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var idOrName string
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "id", &idOrName); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "get", idOrName); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	inspectData, err := c.engine.InspectContainer(ctx, idOrName)
	if err != nil {
		return nil, err
	}

	id, _ := inspectData["Id"].(string)
	name, _ := inspectData["Name"].(string)
	image := ""
	if cfg, ok := inspectData["Config"].(map[string]any); ok {
		image, _ = cfg["Image"].(string)
	}
	status := ""
	if state, ok := inspectData["State"].(map[string]any); ok {
		status, _ = state["Status"].(string)
	}
	var ports map[string]any
	if netSettings, ok := inspectData["NetworkSettings"].(map[string]any); ok {
		ports, _ = netSettings["Ports"].(map[string]any)
	}

	return newContainerAttrDict(id, name, image, status, ports), nil
}

// listFn implements client.list(all=False) -> list[AttrDict]
func (c *Client) listFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var all bool
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "all?", &all); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "list", ""); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	summaries, err := c.engine.ListContainers(ctx, all)
	if err != nil {
		return nil, err
	}

	containersList := make([]starlark.Value, 0, len(summaries))
	for _, s := range summaries {
		name := ""
		if len(s.Names) > 0 {
			name = s.Names[0]
		}
		containersList = append(containersList, newContainerAttrDict(s.ID, name, s.Image, s.State, nil))
	}

	return starlark.NewList(containersList), nil
}

// startFn implements client.start(target) -> None
func (c *Client) startFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "start", id); err != nil {
		return nil, err
	}

	if !c.isDryRun() {
		ctx := c.getContext(thread)
		if err := c.engine.StartContainer(ctx, id); err != nil {
			return nil, err
		}
	}

	if ad, ok := target.(*AttrDict); ok {
		_ = ad.Set("status", "running")
		_ = ad.Set("Status", "running")
	}

	return starlark.None, nil
}

// stopFn implements client.stop(target, timeout=10) -> None
func (c *Client) stopFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	var timeout = 10
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target, "timeout?", &timeout); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "stop", id); err != nil {
		return nil, err
	}

	if !c.isDryRun() {
		ctx := c.getContext(thread)
		if err := c.engine.StopContainer(ctx, id, timeout); err != nil {
			return nil, err
		}
	}

	if ad, ok := target.(*AttrDict); ok {
		_ = ad.Set("status", "exited")
		_ = ad.Set("Status", "exited")
	}

	return starlark.None, nil
}

// restartFn implements client.restart(target, timeout=10) -> None
func (c *Client) restartFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	var timeout = 10
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target, "timeout?", &timeout); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "restart", id); err != nil {
		return nil, err
	}

	if !c.isDryRun() {
		ctx := c.getContext(thread)
		if err := c.engine.RestartContainer(ctx, id, timeout); err != nil {
			return nil, err
		}
	}

	if ad, ok := target.(*AttrDict); ok {
		_ = ad.Set("status", "running")
		_ = ad.Set("Status", "running")
	}

	return starlark.None, nil
}

// deleteFn implements client.delete(target, force=False, volumes=False) -> None
// Also aliased as client.remove(...)
func (c *Client) deleteFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	var force bool
	var volumes bool
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target, "force?", &force, "volumes?", &volumes); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "manage", "remove", id); err != nil {
		return nil, err
	}

	if !c.isDryRun() {
		ctx := c.getContext(thread)
		if err := c.engine.RemoveContainer(ctx, id, force, volumes); err != nil {
			return nil, err
		}
	}

	if ad, ok := target.(*AttrDict); ok {
		_ = ad.Set("status", "removed")
		_ = ad.Set("Status", "removed")
	}

	return starlark.None, nil
}

// waitFn implements client.wait(target, condition="not-running") -> int
func (c *Client) waitFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	var condition = "not-running"
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target, "condition?", &condition); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "wait", id); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	code, err := c.engine.WaitContainer(ctx, id, condition)
	if err != nil {
		return starlark.MakeInt(code), err
	}
	return starlark.MakeInt(code), nil
}

// inspectFn implements client.inspect(target) -> AttrDict
func (c *Client) inspectFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "inspect", id); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	inspectData, err := c.engine.InspectContainer(ctx, id)
	if err != nil {
		return nil, err
	}

	if ad, ok := target.(*AttrDict); ok {
		if state, ok := inspectData["State"].(map[string]any); ok {
			if status, ok := state["Status"].(string); ok {
				_ = ad.Set("status", status)
				_ = ad.Set("Status", status)
			}
		}
	}

	return NewAttrDict(inspectData), nil
}

// portFn implements client.port(target, port) -> int
func (c *Client) portFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var target starlark.Value
	var portVal starlark.Value
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "target", &target, "port", &portVal); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	var portSpec string
	switch pv := portVal.(type) {
	case starlark.Int:
		portSpec = pv.String()
	case starlark.String:
		portSpec = string(pv)
	default:
		return nil, fmt.Errorf("containers: port must be an int or string, got %s", portVal.Type())
	}

	if err := libkite.Check(thread, "containers", "read", "port", id); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	inspectData, err := c.engine.InspectContainer(ctx, id)
	if err != nil {
		return nil, err
	}

	normKey := NormalizePortKey(portSpec)
	netSettings, _ := inspectData["NetworkSettings"].(map[string]any)
	if netSettings == nil {
		return nil, fmt.Errorf("containers: no NetworkSettings found for container %s", id)
	}
	ports, _ := netSettings["Ports"].(map[string]any)
	if ports == nil {
		return nil, fmt.Errorf("containers: no Ports found for container %s", id)
	}

	rawBindings, ok := ports[normKey]
	if !ok || rawBindings == nil {
		return nil, fmt.Errorf("containers: port %q not exposed or bound on container %s", portSpec, id)
	}

	bindings, ok := rawBindings.([]any)
	if !ok || len(bindings) == 0 {
		return nil, fmt.Errorf("containers: port %q not bound on container %s", portSpec, id)
	}

	bindingMap, ok := bindings[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("containers: unexpected binding format for port %q", portSpec)
	}

	hostPortStr, _ := bindingMap["HostPort"].(string)
	hostPort, err := strconv.Atoi(hostPortStr)
	if err != nil {
		return nil, fmt.Errorf("containers: invalid host port %q: %w", hostPortStr, err)
	}

	return starlark.MakeInt(hostPort), nil
}

// execFn implements client.exec(target, command, env=None, user=None, workdir=None) -> ExecResult
func (c *Client) execFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		target     starlark.Value
		cmdVal     starlark.Value
		envVal     starlark.Value
		user       string
		workingDir string
	)

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"target", &target,
		"command", &cmdVal,
		"env?", &envVal,
		"user?", &user,
		"workdir?", &workingDir,
	); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "exec", id); err != nil {
		return nil, err
	}

	var cmd []string
	switch v := cmdVal.(type) {
	case starlark.String:
		cmd = []string{string(v)}
	case starlark.Indexable:
		cmd = make([]string, v.Len())
		for i := range v.Len() {
			s, ok := starlark.AsString(v.Index(i))
			if !ok {
				return nil, fmt.Errorf("containers: exec command element %d must be string, got %s", i, v.Index(i).Type())
			}
			cmd[i] = s
		}
	default:
		return nil, fmt.Errorf("containers: exec command must be a string or list of strings, got %s", cmdVal.Type())
	}

	var env []string
	if envVal != nil && envVal != starlark.None {
		if envDict, ok, err := libkite.ValueToDict(envVal); err != nil {
			return nil, fmt.Errorf("containers: exec env: %w", err)
		} else if ok {
			for _, item := range envDict.Items() {
				k, ok1 := starlark.AsString(item[0])
				v, ok2 := starlark.AsString(item[1])
				if !ok1 || !ok2 {
					return nil, fmt.Errorf("containers: exec env keys and values must be strings")
				}
				env = append(env, fmt.Sprintf("%s=%s", k, v))
			}
		} else {
			return nil, fmt.Errorf("containers: exec env must be a dictionary or struct, got %s", envVal.Type())
		}
	}

	if c.isDryRun() {
		return &ExecResult{ExitCode: 0}, nil
	}

	cfg := ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cmd,
		Env:          env,
		User:         user,
		WorkingDir:   workingDir,
	}

	ctx := c.getContext(thread)
	return c.engine.Exec(ctx, id, cfg)
}

// logsFn implements client.logs(target, follow=False, tail="all", stdout=True, stderr=True) -> io.reader
func (c *Client) logsFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		target starlark.Value
		follow bool
		tail   = "all"
		stdout = true
		stderr = true
	)

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"target", &target,
		"follow?", &follow,
		"tail?", &tail,
		"stdout?", &stdout,
		"stderr?", &stderr,
	); err != nil {
		return nil, err
	}

	id, err := extractTargetID(target)
	if err != nil {
		return nil, err
	}

	name := extractTargetName(target, id)

	if err := libkite.Check(thread, "containers", "read", "logs", id); err != nil {
		return nil, err
	}

	opts := LogsOptions{
		Follow: follow,
		Tail:   tail,
		Stdout: stdout,
		Stderr: stderr,
	}

	ctx := c.getContext(thread)
	rc, err := c.engine.Logs(ctx, id, opts)
	if err != nil {
		return nil, err
	}

	libkite.RegisterCleanup(thread, func() {
		_ = rc.Close()
	})
	return iomods.NewReaderWithCloser(rc, rc, fmt.Sprintf("%s.logs", name)), nil
}
