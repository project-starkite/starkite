package sandbox

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/project-starkite/starkite/libkite"
)

func profileFromBody(name string, body ProfileBody, origin string) (Profile, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return Profile{}, fmt.Errorf("sandbox: profile %q: getwd: %w", name, err)
	}
	home, _ := os.UserHomeDir()

	if body.Base == DefaultProfileName {
		return Profile{}, fmt.Errorf("sandbox: profile %q%s: base cannot chain to reserved %q", name, fmtOrigin(origin), DefaultProfileName)
	}
	maxMemMB, parsedTimeout, err := body.validateAndParse()
	if err != nil {
		return Profile{}, fmt.Errorf("sandbox: profile %q%s: %w", name, fmtOrigin(origin), err)
	}

	var base Profile
	if body.Base != "" {
		if !isBuiltinProfile(body.Base) {
			return Profile{}, fmt.Errorf("sandbox: profile %q%s: base %q must name a built-in profile", name, fmtOrigin(origin), body.Base)
		}
		loadedBase, err := loadProfileResolved(body.Base)
		if err != nil {
			return Profile{}, fmt.Errorf("sandbox: profile %q%s: base %q: %w",
				name, fmtOrigin(origin), body.Base, err)
		}
		base = loadedBase
	}

	p := Profile{
		Name:             name,
		Enabled:          true,
		Driver:           base.Driver,
		Image:            base.Image,
		Network:          base.Network,
		NetworkAllow:     append([]string(nil), base.NetworkAllow...),
		MaxMemoryMB:      base.MaxMemoryMB,
		Timeout:          base.Timeout,
		NoExec:           base.NoExec,
		AllowedExecPaths: append([]string(nil), base.AllowedExecPaths...),
		Paths: PathsSpec{
			Read:  append([]string(nil), base.Paths.Read...),
			Write: append([]string(nil), base.Paths.Write...),
		},
		Exec: ExecPolicySpec{
			Allow: append([]string(nil), base.Exec.Allow...),
			Deny:  append([]string(nil), base.Exec.Deny...),
		},
		Calls: CallsPolicySpec{
			Allow: append([]string(nil), base.Calls.Allow...),
			Deny:  append([]string(nil), base.Calls.Deny...),
		},
		Env: EnvPolicySpec{
			Inherit: base.Env.Inherit,
			Vars:    make(map[string]*string),
		},
	}
	maps.Copy(p.Env.Vars, base.Env.Vars)

	if body.Enabled != nil {
		p.Enabled = *body.Enabled
	} else if body.Base != "" {
		p.Enabled = base.Enabled
	}

	if body.Driver != "" {
		p.Driver = body.Driver
	}
	if p.Driver == "" {
		p.Driver = DriverDefault
	}
	if body.Image != "" {
		p.Image = body.Image
	}

	if body.MaxMemory != "" {
		p.MaxMemoryMB = maxMemMB
	}
	if body.Timeout != "" {
		p.Timeout = parsedTimeout
	}

	if body.Network.Mode != "" {
		switch body.Network.Mode {
		case string(NetworkHost):
			p.Network = NetworkHost
		case string(NetworkLoopback):
			p.Network = NetworkLoopback
		case string(NetworkNone):
			p.Network = NetworkNone
		default:
			return Profile{}, fmt.Errorf("sandbox: profile %q%s: unknown network mode %q",
				name, fmtOrigin(origin), body.Network.Mode)
		}
	} else if slices.Contains(body.Network.Deny, "*") {
		p.Network = NetworkNone
		p.NetworkAllow = nil
	} else if p.Network == "" {
		if len(body.Network.Allow) > 0 {
			p.Network = NetworkHost
		} else {
			p.Network = NetworkNone
		}
	}
	if len(body.Network.Allow) > 0 && !slices.Contains(body.Network.Deny, "*") {
		p.NetworkAllow = append(p.NetworkAllow, body.Network.Allow...)
	}
	if len(body.Network.Deny) > 0 {
		if slices.Contains(body.Network.Deny, "*") {
			p.NetworkDeny = []string{"*"}
		} else {
			p.NetworkDeny = append(p.NetworkDeny, body.Network.Deny...)
		}
	}

	// Paths
	p.Paths.Read = append(p.Paths.Read, body.Paths.Read...)
	p.Paths.Write = append(p.Paths.Write, body.Paths.Write...)

	// Mounts synthesis
	mounts, err := compilePaths(cwd, home, p.Paths, body.Mounts, base.Mounts)
	if err != nil {
		return Profile{}, fmt.Errorf("sandbox: profile %q%s: %w", name, fmtOrigin(origin), err)
	}
	if p.Network == NetworkHost {
		mounts = ResolveNetworkAssetMounts(mounts)
	}
	p.Mounts = mounts

	// Exec & W^X
	p.Exec.Allow = append(p.Exec.Allow, body.Exec.Allow...)
	p.Exec.Deny = append(p.Exec.Deny, body.Exec.Deny...)
	if (len(body.Exec.Allow) > 0 || len(body.AllowedExecPaths) > 0) && !slices.Contains(body.Exec.Deny, "*") {
		filtered := p.Exec.Deny[:0]
		for _, d := range p.Exec.Deny {
			if d != "*" {
				filtered = append(filtered, d)
			}
		}
		p.Exec.Deny = filtered
	}

	if body.NoExec != nil {
		p.NoExec = *body.NoExec
	} else if len(p.Exec.Allow) == 0 && len(body.AllowedExecPaths) == 0 && (len(p.Exec.Deny) == 0 || slices.Contains(p.Exec.Deny, "*")) {
		if body.Base == "" {
			p.NoExec = true
		}
	} else if len(p.Exec.Allow) > 0 {
		if slices.Contains(p.Exec.Allow, "*") {
			p.NoExec = false
		} else {
			p.NoExec = false
			p.AllowedExecPaths = append(p.AllowedExecPaths, ResolveExecutablePaths(p.Exec.Allow, cwd, home)...)
		}
	}

	if len(body.AllowedExecPaths) > 0 {
		if body.NoExec == nil {
			p.NoExec = false
		}
		execSeen := make(map[string]struct{}, len(p.AllowedExecPaths)+len(body.AllowedExecPaths))
		for _, existing := range p.AllowedExecPaths {
			execSeen[existing] = struct{}{}
		}
		addExecPath := func(pathStr string) {
			clean := filepath.Clean(pathStr)
			if clean == "" {
				return
			}
			if _, ok := execSeen[clean]; !ok {
				execSeen[clean] = struct{}{}
				p.AllowedExecPaths = append(p.AllowedExecPaths, clean)
			}
		}
		for i, rawPath := range body.AllowedExecPaths {
			expanded := expandPath(rawPath, cwd, home)
			if expanded == "" || !isHostAbs(expanded) {
				return Profile{}, fmt.Errorf("sandbox: profile %q%s: allowed_exec_paths[%d]: %q must be an absolute path",
					name, fmtOrigin(origin), i, rawPath)
			}
			if _, err := os.Lstat(expanded); err == nil {
				for _, hop := range resolveSymlinkChain(expanded) {
					addExecPath(hop)
				}
			} else {
				addExecPath(expanded)
			}
		}
	}

	// Calls
	p.Calls.Allow = append(p.Calls.Allow, body.Calls.Allow...)
	p.Calls.Deny = append(p.Calls.Deny, body.Calls.Deny...)

	// Env
	if body.Env.Inherit {
		p.Env.Inherit = true
	}
	maps.Copy(p.Env.Vars, body.Env.Vars)

	return p, nil
}

func compilePaths(cwd, home string, paths PathsSpec, explicitMounts []mountSpec, baseMounts []Mount) ([]Mount, error) {
	writeSet := make(map[string]bool, len(paths.Write))
	writes := make([]string, 0, len(paths.Write))
	for _, p := range paths.Write {
		exp := expandPath(p, cwd, home)
		if exp == "" {
			continue
		}
		clean := filepath.Clean(exp)
		if !writeSet[clean] {
			writeSet[clean] = true
			writes = append(writes, clean)
		}
	}

	reads := make([]string, 0, len(paths.Read))
	readSet := make(map[string]bool, len(paths.Read))
	for _, p := range paths.Read {
		exp := expandPath(p, cwd, home)
		if exp == "" {
			continue
		}
		clean := filepath.Clean(exp)
		if writeSet[clean] {
			continue
		}
		if !readSet[clean] {
			readSet[clean] = true
			reads = append(reads, clean)
		}
	}

	type pathEntry struct {
		path string
		mode MountMode
	}
	allPaths := make([]pathEntry, 0, len(writes)+len(reads))
	for _, w := range writes {
		allPaths = append(allPaths, pathEntry{path: w, mode: MountRW})
	}
	for _, r := range reads {
		allPaths = append(allPaths, pathEntry{path: r, mode: MountRO})
	}

	slices.SortFunc(allPaths, func(a, b pathEntry) int {
		if len(a.path) != len(b.path) {
			return len(a.path) - len(b.path)
		}
		return strings.Compare(a.path, b.path)
	})

	capacity := len(allPaths) + len(baseMounts) + len(explicitMounts) + 1
	mounts := make([]Mount, 0, capacity)
	destIdx := make(map[string]int, capacity)
	for _, ap := range allPaths {
		destIdx[ap.path] = len(mounts)
		mounts = append(mounts, Mount{
			Source:      ap.path,
			Destination: ap.path,
			Type:        MountBind,
			Mode:        ap.mode,
		})
	}

	// Base mounts: child paths take precedence over inherited destinations.
	for _, bm := range baseMounts {
		if _, exists := destIdx[bm.Destination]; exists {
			continue
		}
		destIdx[bm.Destination] = len(mounts)
		mounts = append(mounts, bm)
	}

	// Explicit mounts override existing destinations.
	for i, m := range explicitMounts {
		decM, err := decodeMount(m, cwd, home)
		if err != nil {
			return nil, fmt.Errorf("mount[%d]: %w", i, err)
		}
		if idx, exists := destIdx[decM.Destination]; exists {
			mounts[idx] = decM
		} else {
			destIdx[decM.Destination] = len(mounts)
			mounts = append(mounts, decM)
		}
	}

	// Always ensure /tmp tmpfs mount is present if not already declared.
	if _, hasTmp := destIdx["/tmp"]; !hasTmp {
		mounts = append(mounts, Mount{
			Destination: "/tmp",
			Type:        MountTmpfs,
			Mode:        MountRW,
		})
	}

	return mounts, nil
}

func decodeMount(m mountSpec, cwd, home string) (Mount, error) {
	out := Mount{
		Source:      expandPath(m.Source, cwd, home),
		Destination: expandPath(m.Destination, cwd, home),
	}

	if out.Destination == "" {
		return Mount{}, fmt.Errorf("destination is required")
	}

	switch m.Type {
	case "", string(MountBind):
		out.Type = MountBind
		if out.Source == "" {
			return Mount{}, fmt.Errorf("bind mount requires source")
		}
	case string(MountTmpfs):
		out.Type = MountTmpfs
		if m.Source != "" {
			return Mount{}, fmt.Errorf("tmpfs mount must not specify source (got %q)", m.Source)
		}
	default:
		return Mount{}, fmt.Errorf("unknown mount type %q (want %q or %q)", m.Type, MountBind, MountTmpfs)
	}

	switch m.Mode {
	case string(MountRO):
		out.Mode = MountRO
	case string(MountRW):
		out.Mode = MountRW
	case "":
		if out.Type == MountTmpfs {
			out.Mode = MountRW
		} else {
			out.Mode = MountRO
		}
	default:
		return Mount{}, fmt.Errorf("unknown mode %q (want %q or %q)", m.Mode, MountRO, MountRW)
	}

	if !isContainerAbs(out.Destination) {
		return Mount{}, fmt.Errorf("destination %q must be an absolute path", out.Destination)
	}
	if out.Type == MountBind && !isHostAbs(out.Source) {
		return Mount{}, fmt.Errorf("source %q must be an absolute path", out.Source)
	}

	return out, nil
}

func isContainerAbs(p string) bool {
	return strings.HasPrefix(p, "/") || filepath.IsAbs(p)
}

func isHostAbs(p string) bool {
	return filepath.IsAbs(p) || filepath.VolumeName(p) != "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\")
}

// ParseMemoryMB parses a memory limit specification (e.g., "512MB", "2GiB", "512K") into megabytes.
func ParseMemoryMB(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	trimmed := strings.TrimSpace(s)
	upper := strings.ToUpper(trimmed)
	var numStr string
	var unit string
	switch {
	case strings.HasSuffix(upper, "GIB"):
		unit = "G"
		numStr = trimmed[:len(trimmed)-3]
	case strings.HasSuffix(upper, "GI"), strings.HasSuffix(upper, "GB"):
		unit = "G"
		numStr = trimmed[:len(trimmed)-2]
	case strings.HasSuffix(upper, "G"):
		unit = "G"
		numStr = trimmed[:len(trimmed)-1]
	case strings.HasSuffix(upper, "MIB"):
		unit = "M"
		numStr = trimmed[:len(trimmed)-3]
	case strings.HasSuffix(upper, "MI"), strings.HasSuffix(upper, "MB"):
		unit = "M"
		numStr = trimmed[:len(trimmed)-2]
	case strings.HasSuffix(upper, "M"):
		unit = "M"
		numStr = trimmed[:len(trimmed)-1]
	case strings.HasSuffix(upper, "KIB"):
		unit = "K"
		numStr = trimmed[:len(trimmed)-3]
	case strings.HasSuffix(upper, "KI"), strings.HasSuffix(upper, "KB"):
		unit = "K"
		numStr = trimmed[:len(trimmed)-2]
	case strings.HasSuffix(upper, "K"):
		unit = "K"
		numStr = trimmed[:len(trimmed)-1]
	default:
		unit = "M"
		numStr = trimmed
	}
	val, err := strconv.ParseInt(strings.TrimSpace(numStr), 10, 64)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("invalid memory format: %q", s)
	}
	switch unit {
	case "G":
		if val > (math.MaxInt64 / 1024) {
			return 0, fmt.Errorf("invalid memory format: %q overflows", s)
		}
		return val * 1024, nil
	case "K":
		if val == 0 {
			return 0, nil
		}
		return (val + 1023) / 1024, nil
	default:
		return val, nil
	}
}

func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	return time.ParseDuration(s)
}

func validateSources(p Profile, origin string) error {
	for _, m := range p.Mounts {
		if m.Type != MountBind {
			continue
		}
		if _, err := os.Stat(m.Source); err != nil {
			return fmt.Errorf("sandbox: profile %q%s: bind source %q does not exist on the host",
				p.Name, fmtOrigin(origin), m.Source)
		}
	}
	return nil
}

func expandPath(p, cwd, home string) string {
	if p == "" {
		return ""
	}
	if p == "." || p == "$CWD" {
		return cwd
	}
	if after, ok := strings.CutPrefix(p, "./"); ok {
		return filepath.Join(cwd, after)
	}
	if after, ok := strings.CutPrefix(p, `.\`); ok {
		return filepath.Join(cwd, after)
	}
	if rest, ok := strings.CutPrefix(p, "$CWD/"); ok {
		return filepath.Join(cwd, rest)
	}
	if rest, ok := strings.CutPrefix(p, `$CWD\`); ok {
		return filepath.Join(cwd, rest)
	}
	if home != "" {
		if p == "$HOME" || p == "~" {
			return home
		}
		if rest, ok := strings.CutPrefix(p, "$HOME/"); ok {
			return filepath.Join(home, rest)
		}
		if rest, ok := strings.CutPrefix(p, `$HOME\`); ok {
			return filepath.Join(home, rest)
		}
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			return filepath.Join(home, rest)
		}
		if rest, ok := strings.CutPrefix(p, `~\`); ok {
			return filepath.Join(home, rest)
		}
	}
	return p
}

func fmtOrigin(origin string) string {
	if origin == "" {
		return ""
	}
	return " (" + origin + ")"
}

func errWithOrigin(err error, origin string) error {
	if origin == "" {
		return err
	}
	return fmt.Errorf("%s: %w", origin, err)
}

// CompilePermissions compiles a sandbox.Profile into a *libkite.PermissionConfig.
func (p Profile) CompilePermissions() *libkite.PermissionConfig {
	if !p.Enabled {
		return &libkite.PermissionConfig{
			Allow:   []string{"*.*"},
			Deny:    append(slices.Clone(p.Calls.Deny), libkite.ExecDenyRules(p.Exec.Deny)...),
			Default: libkite.DefaultAllow,
		}
	}

	cfg := &libkite.PermissionConfig{
		Default: libkite.DefaultDeny,
	}

	mountReads := make([]string, 0, len(p.Paths.Read)+len(p.Mounts))
	mountReads = append(mountReads, p.Paths.Read...)
	mountWrites := make([]string, 0, len(p.Paths.Write)+len(p.Mounts))
	mountWrites = append(mountWrites, p.Paths.Write...)

	hasNonTmpMount := false
	for _, m := range p.Mounts {
		if m.Destination == "/tmp" {
			if m.Mode == MountRW {
				mountWrites = append(mountWrites, "/tmp")
			} else {
				mountReads = append(mountReads, "/tmp")
			}
			continue
		}
		hasNonTmpMount = true
		if m.Mode == MountRW {
			mountWrites = append(mountWrites, m.Destination)
			if m.Type == MountBind && m.Source != "" && m.Source != m.Destination {
				mountWrites = append(mountWrites, m.Source)
			}
		} else {
			mountReads = append(mountReads, m.Destination)
			if m.Type == MountBind && m.Source != "" && m.Source != m.Destination {
				mountReads = append(mountReads, m.Source)
			}
		}
	}

	if len(mountReads) > 0 {
		cfg.Allow = append(cfg.Allow, libkite.PathReadRules(mountReads)...)
	}
	if len(mountWrites) > 0 {
		cfg.Allow = append(cfg.Allow, libkite.PathWriteRules(mountWrites)...)
	}

	if len(p.Paths.Read) > 0 || len(p.Paths.Write) > 0 || hasNonTmpMount {
		if !slices.Contains(p.Calls.Deny, "os.env") {
			cfg.Allow = append(cfg.Allow, "os.env")
		}
		if !slices.Contains(p.Calls.Deny, "io.prompt") {
			cfg.Allow = append(cfg.Allow, "io.prompt")
		}
	}

	if len(p.Exec.Allow) > 0 {
		cfg.Allow = append(cfg.Allow, libkite.ExecAllowRules(p.Exec.Allow)...)
	}
	if len(p.Exec.Deny) > 0 {
		cfg.Deny = append(cfg.Deny, libkite.ExecDenyRules(p.Exec.Deny)...)
	}
	if !p.NoExec && len(p.AllowedExecPaths) > 0 && len(p.Exec.Allow) == 0 {
		cfg.Allow = append(cfg.Allow, libkite.ExecAllowRules(p.AllowedExecPaths)...)
	}

	if (p.Network != "" && p.Network != NetworkNone) || len(p.NetworkAllow) > 0 {
		netRules := libkite.NetworkAllowRules(string(p.Network), p.NetworkAllow)
		cfg.Allow = append(cfg.Allow, netRules...)
	}

	if len(p.NetworkDeny) > 0 {
		if slices.Contains(p.NetworkDeny, "*") {
			cfg.Deny = append(cfg.Deny, libkite.NetworkAllowRules("host", nil)...)
		} else {
			cfg.Deny = append(cfg.Deny, libkite.SynthesizeNetworkRules(p.NetworkDeny)...)
		}
	}

	cfg.Allow = append(cfg.Allow, p.Calls.Allow...)
	cfg.Deny = append(cfg.Deny, p.Calls.Deny...)

	return cfg
}

// CompileEnv compiles the execution environment based on the profile's Env policy.
func (p Profile) CompileEnv(hostEnv []string) []string {
	res, _ := p.SynthesizeEnv(hostEnv, nil, false)
	return res
}
