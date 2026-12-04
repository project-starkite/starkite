package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CLIOverrides holds granular CLI flag overrides applied on top of a resolved Profile.
type CLIOverrides struct {
	Enabled      *bool
	Driver       string
	Mounts       []string
	PathRead     []string
	PathWrite    []string
	CallAllow    []string
	CallDeny     []string
	ExecAllow    []string
	ExecDeny     []string
	NetworkAllow []string
	NetworkDeny  []string
	NetworkMode  string
	MaxMemory    string
}

// HasCapabilityOverrides reports whether any additive capability flag was set.
func (o CLIOverrides) HasCapabilityOverrides() bool {
	return len(o.Mounts) > 0 || len(o.PathRead) > 0 || len(o.PathWrite) > 0 ||
		len(o.CallAllow) > 0 || len(o.CallDeny) > 0 ||
		len(o.ExecAllow) > 0 || len(o.ExecDeny) > 0 ||
		len(o.NetworkAllow) > 0 || len(o.NetworkDeny) > 0 ||
		o.NetworkMode != "" || o.MaxMemory != ""
}

// splitCommaList expands comma-separated CLI flag entries and trims whitespace.
func splitCommaList(items []string) []string {
	var out []string
	for _, raw := range items {
		for part := range strings.SplitSeq(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// ApplyCLIOverrides applies command-line flag overrides onto the receiving Profile.
func (p *Profile) ApplyCLIOverrides(o CLIOverrides) error {
	if o.Enabled != nil {
		p.Enabled = *o.Enabled
		if !p.Enabled {
			if p.Name == "" {
				p.Name = ProfileUnconfined
			}
			p.NoExec = false
			if p.Network == "" {
				p.Network = NetworkHost
			}
		}
	}

	if o.Driver != "" {
		p.Driver = o.Driver
	}
	if p.Driver == "" {
		p.Driver = DriverDefault
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("sandbox: getwd: %w", err)
	}
	home, _ := os.UserHomeDir()

	if len(o.PathRead) > 0 || len(o.PathWrite) > 0 {
		for _, raw := range o.PathRead {
			if trimmed := strings.TrimSpace(raw); trimmed != "" {
				p.Paths.Read = append(p.Paths.Read, trimmed)
			}
		}
		for _, raw := range o.PathWrite {
			if trimmed := strings.TrimSpace(raw); trimmed != "" {
				p.Paths.Write = append(p.Paths.Write, trimmed)
			}
		}
		mounts, err := compilePaths(cwd, home, p.Paths, nil, p.Mounts)
		if err != nil {
			return fmt.Errorf("sandbox: cli path overrides: %w", err)
		}
		p.Mounts = mounts
	}

	if len(o.Mounts) > 0 {
		mountIdx := make(map[string]int, len(p.Mounts)+len(o.Mounts))
		for j, em := range p.Mounts {
			mountIdx[strings.ToLower(filepath.Clean(em.Destination))] = j
		}
		for _, spec := range o.Mounts {
			m, err := ParseMountFlag(spec, cwd, home)
			if err != nil {
				return fmt.Errorf("sandbox: invalid --sandbox-mount %q: %w", spec, err)
			}
			key := strings.ToLower(filepath.Clean(m.Destination))
			if idx, exists := mountIdx[key]; exists {
				p.Mounts[idx] = m
			} else {
				mountIdx[key] = len(p.Mounts)
				p.Mounts = append(p.Mounts, m)
			}
		}
	}

	if o.NetworkMode != "" {
		switch NetworkMode(o.NetworkMode) {
		case NetworkHost, NetworkLoopback, NetworkNone:
			p.Network = NetworkMode(o.NetworkMode)
		default:
			return fmt.Errorf("sandbox: invalid --sandbox-net-mode %q (must be host, loopback, or none)", o.NetworkMode)
		}
	}

	netAllow := splitCommaList(o.NetworkAllow)
	if len(netAllow) > 0 {
		if slices.Contains(netAllow, "*") {
			p.Network = NetworkHost
			p.NetworkAllow = []string{"*"}
			p.NetworkDeny = slices.DeleteFunc(p.NetworkDeny, func(d string) bool { return d == "*" })
		} else {
			if p.Network == "" || p.Network == NetworkNone {
				p.Network = NetworkHost
			}
			p.NetworkAllow = append(p.NetworkAllow, netAllow...)
		}
	}

	netDeny := splitCommaList(o.NetworkDeny)
	if len(netDeny) > 0 {
		if slices.Contains(netDeny, "*") {
			p.Network = NetworkNone
			p.NetworkAllow = nil
			p.NetworkDeny = []string{"*"}
		} else {
			p.NetworkDeny = append(p.NetworkDeny, netDeny...)
		}
	}

	if p.Network == NetworkHost || len(p.NetworkAllow) > 0 {
		p.Mounts = ResolveNetworkAssetMounts(p.Mounts)
	}

	if o.MaxMemory != "" {
		mem, err := ParseMemoryMB(o.MaxMemory)
		if err != nil {
			return fmt.Errorf("sandbox: invalid --sandbox-max-memory %q: %w", o.MaxMemory, err)
		}
		p.MaxMemoryMB = mem
	}

	execAllow := splitCommaList(o.ExecAllow)
	if len(execAllow) > 0 {
		p.Exec.Allow = append(p.Exec.Allow, execAllow...)
		// Remove wildcard "*" from Exec.Deny inherited from deny-all/sandbox-path
		// so explicit allow entries can take effect.
		filteredDeny := p.Exec.Deny[:0]
		for _, d := range p.Exec.Deny {
			if d != "*" {
				filteredDeny = append(filteredDeny, d)
			}
		}
		p.Exec.Deny = filteredDeny
		p.NoExec = false
		if slices.Contains(p.Exec.Allow, "*") {
			p.AllowedExecPaths = nil
		} else {
			resolvedList := ResolveExecutablePaths(execAllow, cwd, home)
			execSeen := make(map[string]struct{}, len(p.AllowedExecPaths)+len(resolvedList))
			for _, existing := range p.AllowedExecPaths {
				execSeen[existing] = struct{}{}
			}
			for _, resolved := range resolvedList {
				if _, ok := execSeen[resolved]; !ok {
					execSeen[resolved] = struct{}{}
					p.AllowedExecPaths = append(p.AllowedExecPaths, resolved)
				}
			}
		}
	}

	execDeny := splitCommaList(o.ExecDeny)
	if len(execDeny) > 0 {
		p.Exec.Deny = append(p.Exec.Deny, execDeny...)
		if slices.Contains(execDeny, "*") && len(p.Exec.Allow) == 0 {
			p.NoExec = true
		}
	}

	if len(o.CallAllow) > 0 {
		p.Calls.Allow = append(p.Calls.Allow, splitCommaList(o.CallAllow)...)
	}
	if len(o.CallDeny) > 0 {
		p.Calls.Deny = append(p.Calls.Deny, splitCommaList(o.CallDeny)...)
	}

	return nil
}
