package containers

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
)

func resolvePathString(val starlark.Value) (string, error) {
	if s, ok := starlark.AsString(val); ok {
		if strings.HasPrefix(s, "path(\"") && strings.HasSuffix(s, "\")") {
			s = strings.TrimSuffix(strings.TrimPrefix(s, "path(\""), "\")")
		}
		return s, nil
	}
	if ha, ok := val.(starlark.HasAttrs); ok {
		if attr, err := ha.Attr("string"); err == nil && attr != nil {
			if s, ok := starlark.AsString(attr); ok {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("expected string or fs.path, got %s", val.Type())
}

func (c *Client) buildContainerConfig(
	thread *starlark.Thread,
	image string,
	commandVal starlark.Value,
	portsVal starlark.Value,
	volumesVal starlark.Value,
	envVal starlark.Value,
	network string,
	cpuVal starlark.Value,
	memoryVal starlark.Value,
	autoRemove bool,
) (*ContainerConfig, error) {
	if strings.TrimSpace(image) == "" {
		return nil, fmt.Errorf("containers: image cannot be empty")
	}

	cfg := &ContainerConfig{
		Image: image,
		HostConfig: HostConfig{
			NetworkMode: network,
			AutoRemove:  autoRemove,
		},
	}

	// Command
	if commandVal != nil && commandVal != starlark.None {
		switch cmd := commandVal.(type) {
		case *starlark.List:
			for i := range cmd.Len() {
				s, ok := starlark.AsString(cmd.Index(i))
				if !ok {
					return nil, fmt.Errorf("containers: command list items must be strings")
				}
				cfg.Cmd = append(cfg.Cmd, s)
			}
		case starlark.Tuple:
			for _, item := range cmd {
				s, ok := starlark.AsString(item)
				if !ok {
					return nil, fmt.Errorf("containers: command tuple items must be strings")
				}
				cfg.Cmd = append(cfg.Cmd, s)
			}
		case starlark.String:
			cfg.Cmd = strings.Fields(cmd.GoString())
		default:
			return nil, fmt.Errorf("containers: command must be list, tuple, or string, got %s", commandVal.Type())
		}
	}

	// Env
	if envVal != nil && envVal != starlark.None {
		switch env := envVal.(type) {
		case *starlark.Dict:
			for _, item := range env.Items() {
				k, kOk := starlark.AsString(item[0])
				v, vOk := starlark.AsString(item[1])
				if !kOk || !vOk {
					return nil, fmt.Errorf("containers: env dict keys and values must be strings")
				}
				if k != "" {
					cfg.Env = append(cfg.Env, fmt.Sprintf("%s=%s", k, v))
				}
			}
		case *starlark.List:
			for i := range env.Len() {
				s, ok := starlark.AsString(env.Index(i))
				if !ok {
					return nil, fmt.Errorf("containers: env list items must be strings")
				}
				cfg.Env = append(cfg.Env, s)
			}
		default:
			return nil, fmt.Errorf("containers: env must be dict or list, got %s", envVal.Type())
		}
	}

	// Ports
	if portsVal != nil && portsVal != starlark.None {
		dict, ok, err := libkite.ValueToDict(portsVal)
		if err != nil {
			return nil, fmt.Errorf("containers: ports: %w", err)
		}
		if !ok {
			return nil, fmt.Errorf("containers: ports must be a dict or struct, got %s", portsVal.Type())
		}
		cfg.ExposedPorts = make(map[string]struct{})
		cfg.HostConfig.PortBindings = make(map[string][]PortBinding)

		for _, item := range dict.Items() {
			cPortStr, ok := starlark.AsString(item[0])
			if !ok {
				return nil, fmt.Errorf("containers: port key must be string (e.g. \"5432/tcp\"), got %s", item[0].Type())
			}
			normKey := NormalizePortKey(cPortStr)
			cfg.ExposedPorts[normKey] = struct{}{}

			var hostPortStr string
			if i, ok := item[1].(starlark.Int); ok {
				val, _ := i.Int64()
				if val > 0 {
					hostPortStr = strconv.FormatInt(val, 10)
				}
			} else if s, ok := item[1].(starlark.String); ok {
				hostPortStr = string(s)
			} else {
				return nil, fmt.Errorf("containers: port value must be int or string, got %s", item[1].Type())
			}

			cfg.HostConfig.PortBindings[normKey] = []PortBinding{
				{HostPort: hostPortStr},
			}
		}
	}

	// Volumes
	if volumesVal != nil && volumesVal != starlark.None {
		dict, ok, err := libkite.ValueToDict(volumesVal)
		if err != nil {
			return nil, fmt.Errorf("containers: volumes: %w", err)
		}
		if !ok {
			return nil, fmt.Errorf("containers: volumes must be a dict or struct, got %s", volumesVal.Type())
		}
		for _, item := range dict.Items() {
			hostPath, ok1 := starlark.AsString(item[0])
			containerPath, ok2 := starlark.AsString(item[1])
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("containers: volume keys and values must be string paths")
			}
			if !strings.Contains(containerPath, ":") {
				containerPath += ":rw"
			}
			if isHostBindPath(hostPath) {
				expandedHost := expandContainerHostPath(hostPath)
				canonHost := libkite.CanonicalizePath(expandedHost)
				if err := libkite.Check(thread, "fs", "read", "volume", canonHost); err != nil {
					return nil, err
				}
				if !strings.HasSuffix(containerPath, ":ro") && !strings.HasSuffix(containerPath, ":r") {
					if err := libkite.Check(thread, "fs", "write", "volume", canonHost); err != nil {
						return nil, err
					}
				}
				hostPath = expandedHost
			}
			cfg.HostConfig.Binds = append(cfg.HostConfig.Binds, fmt.Sprintf("%s:%s", hostPath, containerPath))
		}
	}

	// CPU
	if cpuVal != nil && cpuVal != starlark.None {
		var cpuArg any
		if err := startype.Starlark(cpuVal).Go(&cpuArg); err != nil {
			return nil, fmt.Errorf("containers: parse cpu: %w", err)
		}
		nanoCPUs, err := ParseNanoCPUs(cpuArg)
		if err != nil {
			return nil, fmt.Errorf("containers: parse cpu: %w", err)
		}
		cfg.HostConfig.NanoCPUs = nanoCPUs
	}

	// Memory
	if memoryVal != nil && memoryVal != starlark.None {
		var memArg any
		if err := startype.Starlark(memoryVal).Go(&memArg); err != nil {
			return nil, fmt.Errorf("containers: parse memory: %w", err)
		}
		memBytes, err := ParseMemoryBytes(memArg)
		if err != nil {
			return nil, fmt.Errorf("containers: parse memory: %w", err)
		}
		cfg.HostConfig.Memory = memBytes
	}

	return cfg, nil
}

func expandContainerHostPath(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func isWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isHostBindPath(hostPath string) bool {
	if hostPath == "" {
		return false
	}
	if filepath.IsAbs(hostPath) || strings.ContainsAny(hostPath, `/\`) || strings.HasPrefix(hostPath, ".") ||
		hostPath == "~" || strings.HasPrefix(hostPath, "~/") || strings.HasPrefix(hostPath, `~\`) ||
		isWindowsDrivePrefix(hostPath) {
		return true
	}
	_, err := os.Lstat(hostPath)
	return err == nil
}
