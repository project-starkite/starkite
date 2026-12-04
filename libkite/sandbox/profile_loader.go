package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/project-starkite/starkite/libkite"
)

// ResolveProfile resolves a profile name against SandboxConfig or built-in ladder profiles.
func ResolveProfile(profileName string, cfg *SandboxConfig) (Profile, error) {
	if profileName == "" || profileName == DefaultProfileName {
		if cfg != nil {
			if body, ok := cfg.Profiles[DefaultProfileName]; ok {
				p, err := profileFromBody(DefaultProfileName, body, "config")
				if err != nil {
					return Profile{}, err
				}
				if err := validateSources(p, "config"); err != nil {
					return Profile{}, err
				}
				if !cfg.Enabled && body.Enabled == nil {
					p.Enabled = false
				}
				return p, nil
			}
		}
		p, err := LoadProfile(DefaultProfileName)
		if err != nil {
			return Profile{}, err
		}
		if cfg != nil && !cfg.Enabled {
			p.Enabled = false
		}
		return p, nil
	}

	if isBuiltinProfile(profileName) {
		return loadProfileResolved(profileName)
	}

	if cfg != nil {
		if body, ok := cfg.Profiles[profileName]; ok {
			p, err := profileFromBody(profileName, body, "config")
			if err != nil {
				return Profile{}, err
			}
			if err := validateSources(p, "config"); err != nil {
				return Profile{}, err
			}
			return p, nil
		}
	}

	return LoadProfile(profileName)
}

// ResolvePermissions resolves a profile name against SandboxConfig or built-in ladder profiles.
func ResolvePermissions(profileName string, cfg *SandboxConfig) (*libkite.PermissionConfig, error) {
	if profileName == "" {
		if cfg != nil {
			if body, ok := cfg.Profiles[DefaultProfileName]; ok {
				p, err := profileFromBody(DefaultProfileName, body, "config")
				if err != nil {
					return nil, err
				}
				if !cfg.Enabled && body.Enabled == nil {
					p.Enabled = false
				}
				return p.CompilePermissions(), nil
			}
			if !cfg.Enabled {
				return libkite.AllowAllPermissions(), nil
			}
		}
		return libkite.DenyAllPermissions(), nil
	}

	switch profileName {
	case ProfileDenyAll:
		return libkite.DenyAllPermissions(), nil
	case ProfileSandboxPath:
		return libkite.SandboxPathPermissions(), nil
	case ProfileSandboxExec:
		return libkite.SandboxExecPermissions(), nil
	case ProfileSandboxNet:
		return libkite.SandboxNetPermissions(), nil
	case ProfileUnconfined:
		return libkite.AllowAllPermissions(), nil
	}

	p, err := ResolveProfile(profileName, cfg)
	if err != nil {
		return nil, fmt.Errorf("unknown profile %q: %w", profileName, err)
	}
	return p.CompilePermissions(), nil
}

func loadProfileResolved(value string) (Profile, error) {
	if value == "" {
		return Profile{}, nil
	}

	switch value {
	case ProfileDenyAll:
		return Profile{
			Name:    ProfileDenyAll,
			Enabled: true,
			Driver:  DriverDefault,
			Paths:   PathsSpec{Read: nil, Write: nil},
			Exec:    ExecPolicySpec{Deny: []string{"*"}},
			NoExec:  true,
			Network: NetworkNone,
			Mounts: []Mount{
				{Destination: "/tmp", Type: MountTmpfs, Mode: MountRW},
			},
		}, nil
	case ProfileSandboxPath:
		cwd, _ := os.Getwd()
		return Profile{
			Name:    value,
			Enabled: true,
			Driver:  DriverDefault,
			Paths:   PathsSpec{Read: []string{cwd}, Write: []string{cwd}},
			Exec:    ExecPolicySpec{Deny: []string{"*"}},
			NoExec:  true,
			Network: NetworkNone,
			Mounts: []Mount{
				{Source: cwd, Destination: cwd, Type: MountBind, Mode: MountRW},
				{Destination: "/tmp", Type: MountTmpfs, Mode: MountRW},
			},
		}, nil
	case ProfileSandboxExec:
		cwd, _ := os.Getwd()
		return Profile{
			Name:    value,
			Enabled: true,
			Driver:  DriverDefault,
			Paths:   PathsSpec{Read: []string{cwd}, Write: []string{cwd}},
			Exec:    ExecPolicySpec{Allow: []string{"*"}},
			NoExec:  false,
			Network: NetworkNone,
			Mounts: []Mount{
				{Source: cwd, Destination: cwd, Type: MountBind, Mode: MountRW},
				{Destination: "/tmp", Type: MountTmpfs, Mode: MountRW},
			},
		}, nil
	case ProfileSandboxNet:
		cwd, _ := os.Getwd()
		return Profile{
			Name:    value,
			Enabled: true,
			Driver:  DriverDefault,
			Paths:   PathsSpec{Read: []string{cwd}, Write: []string{cwd}},
			Exec:    ExecPolicySpec{Allow: []string{"*"}},
			NoExec:  false,
			Network: NetworkHost,
			Mounts: ResolveNetworkAssetMounts([]Mount{
				{Source: cwd, Destination: cwd, Type: MountBind, Mode: MountRW},
				{Destination: "/tmp", Type: MountTmpfs, Mode: MountRW},
			}),
		}, nil
	case ProfileUnconfined:
		return Profile{
			Name:    ProfileUnconfined,
			Enabled: false,
			Driver:  DriverDefault,
			Network: NetworkHost,
			NoExec:  false,
		}, nil
	}

	if value == DefaultProfileName {
		p, err := loadNamed(DefaultProfileName)
		if errors.Is(err, errProfileNotFound) {
			def, err := loadProfileResolved(ProfileDenyAll)
			if err != nil {
				return Profile{}, err
			}
			def.Name = DefaultProfileName
			return def, nil
		}
		return p, err
	}

	return loadNamed(value)
}

func loadNamed(name string) (Profile, error) {
	paths := []string{"config.yaml"}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, UserConfigFile))
	}

	var defined []string
	var searched []string
	for _, path := range paths {
		cfg, err := readConfigFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				continue
			}
			return Profile{}, err
		}
		if cfg == nil {
			continue
		}
		searched = append(searched, path)
		if body, ok := cfg.Profiles[name]; ok {
			p, err := profileFromBody(name, body, path)
			if err != nil {
				return Profile{}, err
			}
			if err := validateSources(p, path); err != nil {
				return Profile{}, err
			}
			return p, nil
		}
		for n := range cfg.Profiles {
			defined = append(defined, n)
		}
	}

	builtinList := fmt.Sprintf("%s, %s, %s, %s, %s",
		ProfileDenyAll, ProfileSandboxPath, ProfileSandboxExec, ProfileSandboxNet, ProfileUnconfined)

	if len(searched) == 0 {
		return Profile{}, fmt.Errorf(
			"%w: %q (built-ins: %s; no config.yaml found)",
			errProfileNotFound, name, builtinList)
	}
	return Profile{}, fmt.Errorf(
		"%w: %q in %s (defined: %v; built-ins: %s)",
		errProfileNotFound, name, strings.Join(searched, ", "), defined, builtinList)
}

func readConfigFile(path string) (*SandboxConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	return ParseConfigFileData(data, path)
}

// ParseConfigFileData parses configuration bytes, strictly rejecting legacy permissions:.
func ParseConfigFileData(data []byte, origin string) (*SandboxConfig, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("sandbox: parse %s: %w", origin, err)
	}
	if len(root.Content) == 0 {
		return nil, nil
	}
	top := root.Content[0]
	if top.Kind != yaml.MappingNode {
		return nil, nil
	}

	var sandboxNode *yaml.Node
	for i := 0; i < len(top.Content); i += 2 {
		key := top.Content[i].Value
		val := top.Content[i+1]
		if key == "permissions" {
			if val.Kind != 0 && (val.Kind != yaml.ScalarNode || val.Tag != "!!null") {
				return nil, fmt.Errorf("top-level \"permissions:\" section is no longer supported; define capabilities in \"sandbox:\"")
			}
		}
		if key == "sandbox" {
			sandboxNode = val
		}
	}

	if sandboxNode == nil {
		return nil, nil
	}
	return DecodeConfigNode(sandboxNode)
}
