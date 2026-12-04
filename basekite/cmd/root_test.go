package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/sandbox"
)

// resetDefaults resets flag variables and Changed state to defaults.
func resetDefaults() {
	debugMode = false
	outputFormat = "text"
	timeout = 300

	flags := rootCmd.PersistentFlags()
	flags.Lookup("debug").Changed = false
	flags.Lookup("output").Changed = false
	flags.Lookup("timeout").Changed = false
}

func TestEnvDebug(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_DEBUG", "1")
	applyEnvDefaults()
	if !debugMode {
		t.Error("expected debugMode=true when STARKITE_DEBUG=1")
	}
}

func TestEnvDebugTrue(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_DEBUG", "true")
	applyEnvDefaults()
	if !debugMode {
		t.Error("expected debugMode=true when STARKITE_DEBUG=true")
	}
}

func TestEnvDebugFlagOverride(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_DEBUG", "1")
	rootCmd.PersistentFlags().Lookup("debug").Changed = true
	applyEnvDefaults()
	if debugMode {
		t.Error("expected debugMode=false when --debug flag was explicitly set (Changed=true)")
	}
}

func TestEnvOutput(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_OUTPUT", "json")
	applyEnvDefaults()
	if outputFormat != "json" {
		t.Errorf("expected outputFormat=json, got %s", outputFormat)
	}
}

func TestEnvTimeout(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_TIMEOUT", "60")
	applyEnvDefaults()
	if timeout != 60 {
		t.Errorf("expected timeout=60, got %d", timeout)
	}
}

func TestEnvTimeoutInvalid(t *testing.T) {
	resetDefaults()
	t.Setenv("STARKITE_TIMEOUT", "abc")
	applyEnvDefaults()
	if timeout != 300 {
		t.Errorf("expected timeout=300 (default) for invalid env, got %d", timeout)
	}
}

func resetSandboxFlags() {
	sandboxEnabled = true
	sandboxProfile = ""
	sandboxDriver = ""
	sandboxMounts = nil
	sandboxPathRead = nil
	sandboxPathWrite = nil
	sandboxCallAllow = nil
	sandboxCallDeny = nil
	sandboxExecAllow = nil
	sandboxExecDeny = nil
	sandboxNetAllow = nil
	sandboxNetDeny = nil
	sandboxNetMode = ""
	sandboxMaxMemory = ""

	flags := rootCmd.PersistentFlags()
	for _, name := range []string{
		"sandbox-enabled", "sandbox-profile", "sandbox-driver",
		"sandbox-mount", "sandbox-path-read", "sandbox-path-write",
		"sandbox-call-allow", "sandbox-call-deny",
		"sandbox-exec-allow", "sandbox-exec-deny",
		"sandbox-net-allow", "sandbox-net-deny",
		"sandbox-net-mode", "sandbox-max-memory",
	} {
		if f := flags.Lookup(name); f != nil {
			f.Changed = false
		}
	}
}

func TestSandboxFlags(t *testing.T) {
	defer resetSandboxFlags()

	t.Run("default resolution", func(t *testing.T) {
		resetSandboxFlags()
		if !sandboxEnabled {
			t.Error("expected sandboxEnabled=true by default")
		}
		if sandboxProfile != "" {
			t.Errorf("expected empty sandboxProfile, got %q", sandboxProfile)
		}
		prof, err := ResolveActiveProfile()
		if err != nil {
			t.Fatalf("ResolveActiveProfile: %v", err)
		}
		if prof.Name != sandbox.DefaultProfileName {
			t.Errorf("prof.Name = %q, want %q", prof.Name, sandbox.DefaultProfileName)
		}
		if !prof.Enabled {
			t.Error("expected prof.Enabled=true")
		}
		if !prof.NoExec {
			t.Error("expected prof.NoExec=true under default deny-all")
		}
		if prof.Network != sandbox.NetworkNone {
			t.Errorf("prof.Network = %q, want %q", prof.Network, sandbox.NetworkNone)
		}
		perms := prof.CompilePermissions()
		if perms.Default != libkite.DefaultDeny {
			t.Errorf("perms.Default = %v, want DefaultDeny", perms.Default)
		}
	})

	t.Run("sandbox-enabled=false disables sandbox", func(t *testing.T) {
		resetSandboxFlags()
		sandboxEnabled = false
		rootCmd.PersistentFlags().Lookup("sandbox-enabled").Changed = true

		p, err := GetSandbox()
		if err != nil {
			t.Fatalf("GetSandbox: %v", err)
		}
		if !p.IsZero() {
			t.Errorf("expected zero profile when disabled, got %+v", p)
		}

		prof, err := ResolveActiveProfile()
		if err != nil {
			t.Fatalf("ResolveActiveProfile: %v", err)
		}
		if prof.Enabled {
			t.Error("expected prof.Enabled=false")
		}
		perms := prof.CompilePermissions()
		if perms.Default != libkite.DefaultAllow {
			t.Errorf("perms.Default = %v, want DefaultAllow", perms.Default)
		}
	})

	t.Run("sandbox-profile=unconfined disables sandbox", func(t *testing.T) {
		resetSandboxFlags()
		sandboxProfile = "unconfined"

		p, err := GetSandbox()
		if err != nil {
			t.Fatalf("GetSandbox: %v", err)
		}
		if !p.IsZero() {
			t.Errorf("expected zero profile for unconfined, got %+v", p)
		}

		prof, err := ResolveActiveProfile()
		if err != nil {
			t.Fatalf("ResolveActiveProfile: %v", err)
		}
		if prof.Enabled {
			t.Error("expected prof.Enabled=false")
		}
	})

	t.Run("ladder profiles", func(t *testing.T) {
		cases := []struct {
			profile string
			noExec  bool
			network sandbox.NetworkMode
		}{
			{"deny-all", true, sandbox.NetworkNone},
			{"sandbox-path", true, sandbox.NetworkNone},
			{"sandbox-exec", false, sandbox.NetworkNone},
			{"sandbox-net", false, sandbox.NetworkHost},
		}

		for _, tc := range cases {
			t.Run(tc.profile, func(t *testing.T) {
				resetSandboxFlags()
				sandboxProfile = tc.profile
				prof, err := ResolveActiveProfile()
				if err != nil {
					t.Fatalf("ResolveActiveProfile(%s): %v", tc.profile, err)
				}
				if !prof.Enabled {
					t.Errorf("expected prof.Enabled=true for %s", tc.profile)
				}
				if prof.NoExec != tc.noExec {
					t.Errorf("prof.NoExec = %v, want %v", prof.NoExec, tc.noExec)
				}
				if prof.Network != tc.network {
					t.Errorf("prof.Network = %q, want %q", prof.Network, tc.network)
				}
			})
		}
	})

	t.Run("capability flag overrides", func(t *testing.T) {
		resetSandboxFlags()
		sandboxProfile = "sandbox-path"
		sandboxPathRead = []string{"/extra/read"}
		sandboxPathWrite = []string{"/extra/write"}
		sandboxCallAllow = []string{"custom.call"}
		sandboxCallDeny = []string{"denied.call"}
		sandboxExecAllow = []string{"echo"}
		sandboxExecDeny = []string{"rm"}
		sandboxNetAllow = []string{"*"}

		prof, err := ResolveActiveProfile()
		if err != nil {
			t.Fatalf("ResolveActiveProfile: %v", err)
		}
		if prof.NoExec {
			t.Error("expected prof.NoExec=false after sandboxExecAllow")
		}
		if prof.Network != sandbox.NetworkHost {
			t.Errorf("prof.Network = %q, want host", prof.Network)
		}

		perms := prof.CompilePermissions()
		if !slices.Contains(perms.Allow, "custom.call") {
			t.Errorf("perms missing custom.call: %v", perms.Allow)
		}
		if !slices.Contains(perms.Deny, "denied.call") {
			t.Errorf("perms missing denied.call: %v", perms.Deny)
		}
		if !slices.Contains(perms.Allow, "os.exec(echo)") {
			t.Errorf("perms missing os.exec(echo): %v", perms.Allow)
		}
		if !slices.Contains(perms.Deny, "os.exec(rm)") {
			t.Errorf("perms missing os.exec(rm): %v", perms.Deny)
		}
	})

	t.Run("legacy flags rejected", func(t *testing.T) {
		legacyFlags := []string{
			"--permissions",
			"--allow-all",
			"--allow-fs",
			"--sandboxed",
			"--sandbox-opaque",
			"--sandbox-net-access",
			"--sandbox-net",
			"--sandbox-host",
			"--deny-all",
		}
		for _, flag := range legacyFlags {
			f := rootCmd.PersistentFlags().Lookup(strings.TrimPrefix(flag, "--"))
			if f != nil {
				t.Errorf("legacy flag %q still registered in persistent flags!", flag)
			}
		}
	})
}

func TestGetSandboxDriverPrecedence(t *testing.T) {
	defer resetSandboxFlags()

	t.Run("flag overrides env var", func(t *testing.T) {
		resetSandboxFlags()
		sandboxProfile = "sandbox-path"
		sandboxDriver = "landlock"
		t.Setenv("STARKITE_SANDBOX_PROFILE", "sandbox-net")
		t.Setenv("STARKITE_SANDBOX_DRIVER", "podman")

		p, err := GetSandbox()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Driver != "landlock" {
			t.Errorf("p.Driver = %s, want landlock", p.Driver)
		}
		if p.Name != "sandbox-path" {
			t.Errorf("p.Name = %s, want sandbox-path", p.Name)
		}
	})

	t.Run("env var used when flag empty", func(t *testing.T) {
		resetSandboxFlags()
		sandboxProfile = ""
		sandboxDriver = ""
		t.Setenv("STARKITE_SANDBOX_PROFILE", "sandbox-net")
		t.Setenv("STARKITE_SANDBOX_DRIVER", "seatbelt")

		p, err := GetSandbox()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Driver != "seatbelt" {
			t.Errorf("p.Driver = %s, want seatbelt", p.Driver)
		}
		if p.Network != "host" {
			t.Errorf("p.Network = %s, want host", p.Network)
		}
	})
}

func TestNeedsImplicitRun(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{
			name: "script file without subcommand",
			args: []string{"kite", "./script.star"},
			want: true,
		},
		{
			name: "sandbox flag before script file",
			args: []string{"kite", "--sandbox-net-allow", "./script.star"},
			want: true,
		},
		{
			name: "sandbox profile flag before script file",
			args: []string{"kite", "--sandbox-profile", "sandbox-path", "./script.star"},
			want: true,
		},
		{
			name: "explicit run subcommand",
			args: []string{"kite", "run", "./script.star"},
			want: false,
		},
		{
			name: "explicit test subcommand",
			args: []string{"kite", "test", "./tests/sandbox/..."},
			want: false,
		},
		{
			name: "help flag only",
			args: []string{"kite", "--help"},
			want: false,
		},
		{
			name: "version subcommand",
			args: []string{"kite", "version"},
			want: false,
		},
		{
			name: "script target followed by subcommand name as script arg",
			args: []string{"kite", "./deploy.star", "version"},
			want: true,
		},
		{
			name: "var flag value looks like script without positional target",
			args: []string{"kite", "--var", "x=./a.star"},
			want: false,
		},
		{
			name: "path flag before explicit subcommand",
			args: []string{"kite", "--sandbox-path-read", "./dir", "version"},
			want: false,
		},
		{
			name: "script after double dash",
			args: []string{"kite", "--", "./a.star"},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := needsImplicitRun(tt.args)
			if got != tt.want {
				t.Errorf("needsImplicitRun(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

func TestFlag_SandboxNetRemovedActionableError(t *testing.T) {
	cmd := rootCmd
	cmd.SetArgs([]string{"run", "--sandbox-net", "test.star"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected error passing removed flag --sandbox-net, got nil")
	}
	expectedMsg := "flag '--sandbox-net' has been removed.\n  Network capabilities must be explicitly declared:\n    --sandbox-net-allow or --sandbox-net-allow=*  (allow unrestricted host network egress)\n    --sandbox-net-allow=<endpoint>                (allow specific destination host:port or CIDR)\n    --sandbox-net-deny or --sandbox-net-deny=*    (deny all network access / air-gapped)\n    --sandbox-net-deny=<endpoint>                 (deny specific destination host:port or CIDR)"
	if !strings.Contains(err.Error(), expectedMsg) {
		t.Errorf("error message mismatch:\ngot:  %q\nwant substring: %q", err.Error(), expectedMsg)
	}
}

func TestFlag_SandboxNetAllow_Equivalence(t *testing.T) {
	defer resetSandboxFlags()

	t.Run("bare flag", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-allow"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkAllow) != 1 || overrides.NetworkAllow[0] != "*" {
			t.Errorf("bare --sandbox-net-allow got %v, want [*]", overrides.NetworkAllow)
		}
	})

	t.Run("explicit wildcard", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-allow=*"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkAllow) != 1 || overrides.NetworkAllow[0] != "*" {
			t.Errorf("--sandbox-net-allow=* got %v, want [*]", overrides.NetworkAllow)
		}
	})

	t.Run("scoped endpoint", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-allow=api.github.com:443"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkAllow) != 1 || overrides.NetworkAllow[0] != "api.github.com:443" {
			t.Errorf("--sandbox-net-allow=endpoint got %v, want [api.github.com:443]", overrides.NetworkAllow)
		}
	})
}

func TestFlag_SandboxNetDeny_Equivalence(t *testing.T) {
	defer resetSandboxFlags()

	t.Run("bare flag", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-deny"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkDeny) != 1 || overrides.NetworkDeny[0] != "*" {
			t.Errorf("bare --sandbox-net-deny got %v, want [*]", overrides.NetworkDeny)
		}
	})

	t.Run("explicit wildcard", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-deny=*"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkDeny) != 1 || overrides.NetworkDeny[0] != "*" {
			t.Errorf("--sandbox-net-deny=* got %v, want [*]", overrides.NetworkDeny)
		}
	})

	t.Run("scoped endpoint", func(t *testing.T) {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-deny=10.0.0.0/8"}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if len(overrides.NetworkDeny) != 1 || overrides.NetworkDeny[0] != "10.0.0.0/8" {
			t.Errorf("--sandbox-net-deny=10.0.0.0/8 got %v, want [10.0.0.0/8]", overrides.NetworkDeny)
		}
	})
}

func TestFlag_SandboxNetMode(t *testing.T) {
	defer resetSandboxFlags()

	for _, mode := range []string{"host", "loopback", "none"} {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-net-mode=" + mode}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if overrides.NetworkMode != mode {
			t.Errorf("NetworkMode = %q, want %q", overrides.NetworkMode, mode)
		}
	}
}

func TestFlag_SandboxMaxMemory(t *testing.T) {
	defer resetSandboxFlags()

	for _, mem := range []string{"512MB", "2GB"} {
		resetSandboxFlags()
		if err := rootCmd.ParseFlags([]string{"--sandbox-max-memory=" + mem}); err != nil {
			t.Fatalf("ParseFlags failed: %v", err)
		}
		overrides := currentCLIOverrides()
		if overrides.MaxMemory != mem {
			t.Errorf("MaxMemory = %q, want %q", overrides.MaxMemory, mem)
		}
	}
}

func TestSandboxEnabledFalseOverridesEnvProfile(t *testing.T) {
	defer resetSandboxFlags()
	resetSandboxFlags()
	t.Setenv("STARKITE_SANDBOX_PROFILE", "sandbox-path")

	sandboxEnabled = false
	sandboxProfile = ""
	rootCmd.PersistentFlags().Lookup("sandbox-enabled").Changed = true

	prof, err := ResolveActiveProfile()
	if err != nil {
		t.Fatalf("ResolveActiveProfile: %v", err)
	}
	if prof.Enabled {
		t.Errorf("expected --sandbox-enabled=false to override STARKITE_SANDBOX_PROFILE")
	}
}

func TestRedactSensitiveVars(t *testing.T) {
	in := map[string]any{
		"API_TOKEN": "ghp_secretvalue",
		"region":    "us-east-1",
		"db": map[string]any{
			"password": "hunter2",
			"port":     5432,
		},
	}
	got := redactSensitiveVars(in)
	if got["API_TOKEN"] != "[REDACTED]" {
		t.Errorf("expected API_TOKEN redacted, got %v", got["API_TOKEN"])
	}
	if got["region"] != "us-east-1" {
		t.Errorf("expected region preserved, got %v", got["region"])
	}
	nested, ok := got["db"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested map, got %T", got["db"])
	}
	if nested["password"] != "[REDACTED]" {
		t.Errorf("expected db.password redacted, got %v", nested["password"])
	}
	if nested["port"] != 5432 {
		t.Errorf("expected db.port preserved, got %v", nested["port"])
	}
}

func TestInstallScript_FailClosedChecksum(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test skipped on Windows")
	}
	scriptPath := filepath.Join("..", "..", "scripts", "install.sh")

	syntaxCmd := exec.Command("sh", "-n", scriptPath)
	if out, err := syntaxCmd.CombinedOutput(); err != nil {
		t.Fatalf("sh -n failed: %v\n%s", err, out)
	}

	dryCmd := exec.Command("sh", scriptPath)
	dryCmd.Env = append(os.Environ(), "INSTALL_DRY_RUN=1", "STARKITE_VERSION=v0.12.0")
	if out, err := dryCmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh dry-run failed: %v\n%s", err, out)
	}

	downloadDir := t.TempDir()
	versionDir := filepath.Join(downloadDir, "v0.12.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	binName := "kite-" + runtime.GOOS + "-" + runtime.GOARCH
	payload := []byte("#!/bin/sh\necho ok\n")
	if err := os.WriteFile(filepath.Join(versionDir, binName), payload, 0o644); err != nil {
		t.Fatalf("WriteFile binary failed: %v", err)
	}
	checksumPath := filepath.Join(versionDir, "checksums.txt")
	if err := os.WriteFile(checksumPath, []byte("0000000000000000000000000000000000000000000000000000000000000000  "+binName+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile checksums failed: %v", err)
	}

	baseURL := "file://" + filepath.ToSlash(versionDir)
	prefixDir := t.TempDir()
	cmd := exec.Command("sh", scriptPath)
	cmd.Env = append(os.Environ(),
		"STARKITE_VERSION=v0.12.0",
		"STARKITE_DOWNLOAD_BASE_URL="+baseURL,
		"PREFIX="+prefixDir,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected install.sh to fail on mismatched checksum; output:\n%s", out)
	}
	if !strings.Contains(string(out), "Checksum validation failed") {
		t.Errorf("expected checksum validation failure message, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(prefixDir, "kite")); !os.IsNotExist(err) {
		t.Errorf("expected no binary installed on checksum failure")
	}

	sum := sha256.Sum256(payload)
	validDigest := hex.EncodeToString(sum[:])
	if err := os.WriteFile(checksumPath, []byte(validDigest+"  "+binName+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile valid checksums failed: %v", err)
	}
	prefixDir2 := t.TempDir()
	okCmd := exec.Command("sh", scriptPath)
	okCmd.Env = append(os.Environ(),
		"STARKITE_VERSION=v0.12.0",
		"STARKITE_DOWNLOAD_BASE_URL="+baseURL,
		"PREFIX="+prefixDir2,
	)
	if okOut, err := okCmd.CombinedOutput(); err != nil {
		t.Fatalf("expected install.sh with valid checksum to succeed: %v\n%s", err, okOut)
	}
	if _, err := os.Stat(filepath.Join(prefixDir2, "kite")); err != nil {
		t.Errorf("expected installed kite binary at %s: %v", filepath.Join(prefixDir2, "kite"), err)
	}
}

func TestSandboxEnabledFalseOverridesAppliedEnvProfile(t *testing.T) {
	defer resetSandboxFlags()
	resetSandboxFlags()
	t.Setenv(sandbox.ProfileEnvVar, "sandbox-net")
	applyEnvDefaults()
	sandboxEnabled = false
	rootCmd.PersistentFlags().Lookup("sandbox-enabled").Changed = true

	prof, err := ResolveActiveProfile()
	if err != nil {
		t.Fatalf("ResolveActiveProfile: %v", err)
	}
	if prof.Enabled {
		t.Fatalf("expected --sandbox-enabled=false to override env profile, got %+v", prof)
	}
}

func TestCommandHelpersNilSafeAndDeadlineExitCode(t *testing.T) {
	if CommandContext(nil) == nil {
		t.Fatal("CommandContext(nil) returned nil")
	}
	if CommandOut(nil) != os.Stdout {
		t.Fatal("CommandOut(nil) did not fall back to os.Stdout")
	}
	if got := exitCodeFromError(context.DeadlineExceeded); got != libkite.ExitTimeout {
		t.Fatalf("exitCodeFromError(DeadlineExceeded) = %d, want %d", got, libkite.ExitTimeout)
	}
}
