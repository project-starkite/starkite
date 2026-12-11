package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-starkite/starkite/basekite/varstore"
	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/sandbox"
)

// configSandbox returns the sandbox configuration defined in config.yaml's
// `sandbox:` section, or nil if none are configured.
func configSandbox() *sandbox.SandboxConfig {
	vs := varstore.New()
	if err := vs.LoadDefaults(); err != nil {
		return nil
	}
	return vs.Sandbox
}

func currentCLIOverrides() sandbox.CLIOverrides {
	var enabledOverride *bool
	if f := rootCmd.PersistentFlags().Lookup("sandbox-enabled"); f != nil && f.Changed {
		v := sandboxEnabled
		enabledOverride = &v
	} else if !sandboxEnabled {
		v := false
		enabledOverride = &v
	}

	drv := strings.TrimSpace(sandboxDriver)
	if drv == "" {
		drv = strings.TrimSpace(os.Getenv(sandbox.DriverEnvVar))
	}

	return sandbox.CLIOverrides{
		Enabled:      enabledOverride,
		Driver:       drv,
		Mounts:       sandboxMounts,
		PathRead:     sandboxPathRead,
		PathWrite:    sandboxPathWrite,
		CallAllow:    sandboxCallAllow,
		CallDeny:     sandboxCallDeny,
		ExecAllow:    sandboxExecAllow,
		ExecDeny:     sandboxExecDeny,
		NetworkAllow: sandboxNetAllow,
		NetworkDeny:  sandboxNetDeny,
		NetworkMode:  sandboxNetMode,
		MaxMemory:    sandboxMaxMemory,
	}
}

// ResolveActiveProfile resolves the effective sandbox.Profile for the current CLI invocation.
// By default (when sandboxEnabled is true and no profile is specified), it resolves "default"
// (which falls back to "deny-all" if not defined in config.yaml) and applies all CLI overrides.
func ResolveActiveProfile() (sandbox.Profile, error) {
	overrides := currentCLIOverrides()

	profileFlag := rootCmd.PersistentFlags().Lookup("sandbox-profile")
	cliProfileSet := (profileFlag != nil && profileFlag.Changed) || (profileFlag == nil && strings.TrimSpace(sandboxProfile) != "")
	if !cliProfileSet && strings.TrimSpace(sandboxProfile) != "" {
		// Direct test assignments to sandboxProfile without setting Changed still count as explicit when flag wasn't cleared.
		if envProf := strings.TrimSpace(os.Getenv(sandbox.ProfileEnvVar)); sandboxProfile != envProf {
			cliProfileSet = true
		}
	}

	// If --sandbox-enabled=false was set without an explicit CLI --sandbox-profile, return unconfined with overrides.
	if overrides.Enabled != nil && !*overrides.Enabled && !cliProfileSet {
		p, err := sandbox.LoadProfile(sandbox.ProfileUnconfined)
		if err != nil {
			return sandbox.Profile{}, err
		}
		if err := p.ApplyCLIOverrides(overrides); err != nil {
			return sandbox.Profile{}, err
		}
		return p, nil
	}

	value := strings.TrimSpace(sandboxProfile)
	if value == "" {
		value = strings.TrimSpace(os.Getenv(sandbox.ProfileEnvVar))
	}
	if value == "" {
		value = sandbox.DefaultProfileName
	}

	cfg := configSandbox()

	p, err := sandbox.ResolveProfile(value, cfg)
	if err != nil {
		return sandbox.Profile{}, err
	}
	if err := p.ApplyCLIOverrides(overrides); err != nil {
		return sandbox.Profile{}, err
	}
	return p, nil
}

// GetSandbox resolves the active sandbox profile from the CLI flags or environment.
// It returns a zero Profile when the effective profile has Enabled=false (unconfined).
func GetSandbox() (sandbox.Profile, error) {
	profile, err := ResolveActiveProfile()
	if err != nil {
		return sandbox.Profile{}, err
	}
	if !profile.Enabled {
		return sandbox.Profile{}, nil
	}
	return profile, nil
}

// ResolveRuntimeEnv compiles the effective runtime environment table and sorted slice
// by synthesizing Tier 1 (baseline or inherited), Tier 2 (profile config), and Tier 3 (CLI flags).
func ResolveRuntimeEnv(prof *sandbox.Profile) (map[string]string, []string, error) {
	if prof == nil {
		prof = &sandbox.Profile{}
	}
	envMap, err := prof.SynthesizeEnvMap(os.Environ(), envFlags, envInherit)
	if err != nil {
		return nil, nil, err
	}
	envSlice, err := prof.SynthesizeEnv(os.Environ(), envFlags, envInherit)
	if err != nil {
		return nil, nil, err
	}
	return envMap, envSlice, nil
}

func isRunningInTest() bool {
	if os.Getenv("STARKITE_TEST_FORCE_SANDBOX") != "" {
		return false
	}
	return testing.Testing()
}

// MaybeHandoffToSandbox checks whether a sandbox is requested (via
// --sandbox-profile flag or STARKITE_SANDBOX_PROFILE env var) and routes
// execution through the resolved sandbox driver.
//
// Returns:
//   - (false, nil) when execution continues natively (either unsandboxed or under in-process native confinement)
//   - (true, err) when the sandbox driver handled execution in a subprocess/container (caller must return/exit immediately)
//   - (false, err) when sandbox initialization failed.
func MaybeHandoffToSandbox(ctx context.Context) (bool, error) {
	return MaybeHandoffToSandboxWithScript(ctx, "", nil)
}

// MaybeHandoffToSandboxWithScript checks whether a sandbox is requested and routes
// execution through the resolved sandbox driver, passing scriptPath and an optional
// statically preloaded module closure for runtime asset baseline protection.
func MaybeHandoffToSandboxWithScript(ctx context.Context, scriptPath string, preloaded *libkite.StaticLoadClosure) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if os.Getenv(sandbox.InsideEnvVar) == "1" {
		return false, nil
	}
	if isRunningInTest() {
		return false, nil
	}
	profile, err := GetSandbox()
	if err != nil {
		return false, err
	}
	if profile.IsZero() || !profile.Enabled {
		return false, nil
	}

	cwd, _ := os.Getwd()
	if scriptPath != "" && preloaded == nil {
		if closure, err := libkite.ResolveStaticLoadClosure(scriptPath, cwd, nil); err == nil && closure != nil {
			preloaded = closure
		}
	}

	explicitDriver := strings.TrimSpace(sandboxDriver) != "" ||
		strings.TrimSpace(os.Getenv(sandbox.DriverEnvVar)) != "" ||
		(profile.Driver != "" && profile.Driver != sandbox.DriverDefault && profile.Driver != "auto")

	drvName := profile.Driver
	if drvName == "" || drvName == sandbox.DriverDefault || drvName == "auto" {
		if !explicitDriver {
			d, err := sandbox.AutoDetect()
			if err != nil {
				return false, nil
			}
			if _, isInProc := d.(sandbox.InProcessDriver); !isInProc && d.Name() != sandbox.DriverWindows {
				return false, nil
			}
			drvName = d.Name()
		}
	}

	driver, err := sandbox.Resolve(drvName)
	if err != nil {
		return false, err
	}

	envSlice, err := profile.SynthesizeEnv(os.Environ(), envFlags, envInherit)
	if err != nil {
		return false, err
	}
	spec := &sandbox.ExecutionSpec{
		Command:          os.Args,
		Cwd:              cwd,
		Env:              envSlice,
		Network:          profile.Network,
		NetworkAllow:     profile.NetworkAllow,
		NetworkDeny:      profile.NetworkDeny,
		Mounts:           profile.Mounts,
		MaxMemoryMB:      profile.MaxMemoryMB,
		Timeout:          profile.Timeout,
		Image:            profile.Image,
		ScriptFile:       scriptPath,
		NoExec:           profile.NoExec,
		AllowedExecPaths: profile.AllowedExecPaths,
		Stdin:            os.Stdin,
		Stdout:           os.Stdout,
		Stderr:           os.Stderr,
	}

	if preloaded != nil {
		for _, p := range preloaded.ReadPaths {
			cleanP := filepath.Clean(p)
			alreadyMounted := false
			for _, m := range spec.Mounts {
				if strings.EqualFold(filepath.Clean(m.Destination), cleanP) {
					alreadyMounted = true
					break
				}
			}
			if !alreadyMounted {
				spec.Mounts = append(spec.Mounts, sandbox.Mount{
					Source:      cleanP,
					Destination: cleanP,
					Type:        sandbox.MountBind,
					Mode:        sandbox.MountRO,
				})
			}
		}
	}

	// Case 1: In-process native driver (e.g. Landlock on Linux, Seatbelt on macOS)
	// Apply rules to current running process and continue native execution.
	if inProc, ok := driver.(sandbox.InProcessDriver); ok {
		var hostNames []string
		for _, entry := range os.Environ() {
			if k, _, ok := strings.Cut(entry, "="); ok && k != "" {
				hostNames = append(hostNames, k)
			}
		}
		if err := inProc.ApplyInProcess(spec); err != nil {
			return false, fmt.Errorf("failed to apply in-process sandbox (%s): %w", driver.Name(), err)
		}
		os.Clearenv()
		for _, entry := range spec.Env {
			if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
				_ = os.Setenv(k, v)
			}
		}
		_ = os.Setenv(sandbox.InsideEnvVar, "1")
		if len(hostNames) > 0 {
			_ = os.Setenv("STARKITE_HOST_ENV_NAMES", strings.Join(hostNames, ","))
		}
		return false, nil
	}

	// Case 2: Out-of-process container / external provider (podman, docker, nerdctl, gvisor)
	// Execute the command wrapped inside the sandbox container.
	os.Setenv(sandbox.InsideEnvVar, "1")
	spec.SelfHandoff = true
	spec.Env = append(spec.Env, fmt.Sprintf("%s=1", sandbox.InsideEnvVar))

	var hostNames []string
	for _, entry := range os.Environ() {
		if k, _, ok := strings.Cut(entry, "="); ok && k != "" {
			hostNames = append(hostNames, k)
		}
	}
	if len(hostNames) > 0 {
		spec.Env = append(spec.Env, "STARKITE_HOST_ENV_NAMES="+strings.Join(hostNames, ","))
	}

	res, execErr := driver.Exec(ctx, spec)
	if execErr != nil {
		if res != nil && res.ExitCode != 0 {
			return true, &libkite.ExitError{Code: res.ExitCode}
		}
		return true, execErr
	}
	if res != nil && res.ExitCode != 0 {
		return true, &libkite.ExitError{Code: res.ExitCode}
	}
	return true, nil
}
