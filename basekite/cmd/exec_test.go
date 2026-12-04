package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/sandbox"
	"github.com/spf13/pflag"
)

func TestExec_CommandLineParsing(t *testing.T) {
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	var sandboxed bool
	var netAllow []string
	flags.BoolVar(&sandboxed, "sandbox-enabled", false, "")
	flags.StringArrayVar(&netAllow, "sandbox-net-allow", nil, "")
	flags.Lookup("sandbox-net-allow").NoOptDefVal = "*"

	t.Run("with dash-dash delimiter", func(t *testing.T) {
		args := []string{"--sandbox-enabled", "--sandbox-net-allow", "--", "curl", "-s", "https://example.com"}
		target, child, err := parseExecCommandLine(flags, args)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target != "curl" {
			t.Errorf("expected target 'curl', got %q", target)
		}
		if len(child) != 2 || child[0] != "-s" || child[1] != "https://example.com" {
			t.Errorf("unexpected child args: %v", child)
		}
		if !sandboxed {
			t.Error("expected sandboxed=true")
		}
		if len(netAllow) == 0 || netAllow[0] != "*" {
			t.Errorf("expected netAllow=['*'], got %v", netAllow)
		}
	})

	t.Run("without dash-dash delimiter", func(t *testing.T) {
		sandboxed = false
		netAllow = nil
		args := []string{"--sandbox-enabled", "echo", "hello", "world"}
		target, child, err := parseExecCommandLine(flags, args)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target != "echo" {
			t.Errorf("expected target 'echo', got %q", target)
		}
		if len(child) != 2 || child[0] != "hello" || child[1] != "world" {
			t.Errorf("unexpected child args: %v", child)
		}
		if !sandboxed {
			t.Error("expected sandboxed=true")
		}
	})

	t.Run("intercepts --sandbox-net with dash-dash", func(t *testing.T) {
		args := []string{"--sandbox-net", "--", "curl"}
		_, _, err := parseExecCommandLine(flags, args)
		if !errors.Is(err, ErrSandboxNetRemoved) {
			t.Errorf("expected ErrSandboxNetRemoved, got: %v", err)
		}
	})

	t.Run("intercepts --sandbox-net without dash-dash", func(t *testing.T) {
		args := []string{"--sandbox-net", "curl"}
		_, _, err := parseExecCommandLine(flags, args)
		if !errors.Is(err, ErrSandboxNetRemoved) {
			t.Errorf("expected ErrSandboxNetRemoved, got: %v", err)
		}
	})

	t.Run("rejects unknown runner flag without dash-dash", func(t *testing.T) {
		args := []string{"--unknown-runner-flag", "echo"}
		_, _, err := parseExecCommandLine(flags, args)
		if err == nil || !strings.Contains(err.Error(), "unknown flag: --unknown-runner-flag") {
			t.Errorf("expected unknown flag error, got: %v", err)
		}
	})
}

func TestExec_WarnStarlarkPermissionFlags(t *testing.T) {
	oldAllow := sandboxCallAllow
	defer func() { sandboxCallAllow = oldAllow }()
	sandboxCallAllow = []string{"fs.read"}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	os.Stderr = w

	warnIfStarlarkPermissionFlagsPassed("custom-profile")
	w.Close()
	os.Stderr = oldStderr

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	out := buf.String()
	want := "notice: target is a native process; Starlark permissions ignored. Applying kernel sandbox profile [custom-profile].\n"
	if out != want {
		t.Errorf("unexpected notice output: got %q, want %q", out, want)
	}
}

func TestExec_TargetResolution(t *testing.T) {
	tmpDir := t.TempDir()

	subDir := filepath.Join(tmpDir, "submodule")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	_, err := resolveExecTarget(subDir)
	if err == nil || !strings.Contains(err.Error(), "is a directory; use 'kite run'") {
		t.Errorf("expected directory rejection error, got: %v", err)
	}

	if runtime.GOOS != "windows" {
		nonExecFile := filepath.Join(tmpDir, "script.sh")
		if err := os.WriteFile(nonExecFile, []byte("#!/bin/sh\necho hi\n"), 0644); err != nil {
			t.Fatal(err)
		}
		_, err = resolveExecTarget(nonExecFile)
		if err == nil || !strings.Contains(err.Error(), "not executable (missing chmod +x)") {
			t.Errorf("expected non-executable rejection error, got: %v", err)
		}

		if err := os.Chmod(nonExecFile, 0755); err != nil {
			t.Fatal(err)
		}
		resolved, err := resolveExecTarget(nonExecFile)
		if err != nil {
			t.Fatalf("expected successful resolution, got: %v", err)
		}
		if !filepath.IsAbs(resolved) {
			t.Errorf("expected absolute path, got: %s", resolved)
		}
	}

	lookupTarget := "echo"
	if runtime.GOOS == "windows" {
		lookupTarget = "cmd"
	}
	resolvedTarget, err := resolveExecTarget(lookupTarget)
	if err != nil {
		t.Fatalf("expected '%s' in PATH, got: %v", lookupTarget, err)
	}
	if resolvedTarget == "" {
		t.Errorf("expected non-empty path for %s", lookupTarget)
	}

	_, err = resolveExecTarget("nonexistent_binary_xyz_123")
	if err == nil || !strings.Contains(err.Error(), "not found in working directory or $PATH") {
		t.Errorf("expected missing binary error, got: %v", err)
	}
}

func TestExec_RunGuardrail_NonStarlarkScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission test")
	}
	tmpDir := t.TempDir()
	shScript := filepath.Join(tmpDir, "deploy.sh")
	if err := os.WriteFile(shScript, []byte("#!/bin/sh\necho deploy\n"), 0755); err != nil {
		t.Fatal(err)
	}

	_, _, err := resolveRunTarget(shScript)
	if err == nil {
		t.Fatal("expected error running shell script with 'kite run', got nil")
	}
	if !strings.Contains(err.Error(), "is not a Starkite script or module") || !strings.Contains(err.Error(), "Use 'kite exec") {
		t.Errorf("unexpected guardrail error message: %v", err)
	}
}

func TestBoundedBuffer(t *testing.T) {
	t.Run("within capacity", func(t *testing.T) {
		buf := newBoundedBuffer(100)
		n, err := buf.Write([]byte("hello world"))
		if err != nil || n != 11 {
			t.Fatalf("unexpected Write result: (%d, %v)", n, err)
		}
		if buf.Len() != 11 {
			t.Errorf("Len() = %d, want 11", buf.Len())
		}
		if buf.String() != "hello world" {
			t.Errorf("String() = %q, want 'hello world'", buf.String())
		}
	})

	t.Run("exceeding capacity discards oldest bytes", func(t *testing.T) {
		buf := newBoundedBuffer(10)
		_, _ = buf.Write([]byte("12345678"))
		_, _ = buf.Write([]byte("abcdef")) // total 14 bytes, cap is 10
		if buf.Len() != 10 {
			t.Errorf("Len() = %d, want 10", buf.Len())
		}
		want := "5678abcdef"
		if buf.String() != want {
			t.Errorf("String() = %q, want %q", buf.String(), want)
		}
	})

	t.Run("single write larger than capacity keeps trailing bytes", func(t *testing.T) {
		buf := newBoundedBuffer(5)
		_, _ = buf.Write([]byte("0123456789"))
		if buf.Len() != 5 {
			t.Errorf("Len() = %d, want 5", buf.Len())
		}
		want := "56789"
		if buf.String() != want {
			t.Errorf("String() = %q, want %q", buf.String(), want)
		}
	})

	t.Run("multiple overflow writes", func(t *testing.T) {
		buf := newBoundedBuffer(6)
		_, _ = buf.Write([]byte("abc"))
		_, _ = buf.Write([]byte("def"))
		_, _ = buf.Write([]byte("ghi"))
		if buf.Len() != 6 {
			t.Errorf("Len() = %d, want 6", buf.Len())
		}
		want := "defghi"
		if buf.String() != want {
			t.Errorf("String() = %q, want %q", buf.String(), want)
		}
	})
}

func TestExec_SandboxMountAndPathReadFlags(t *testing.T) {
	defer resetSandboxFlags()

	t.Run("repeatable sandbox-mount and comma path-read", func(t *testing.T) {
		resetSandboxFlags()
		tmpDir := t.TempDir()
		dataDir := filepath.Join(tmpDir, "data,2026")
		if err := os.MkdirAll(dataDir, 0755); err != nil {
			t.Fatal(err)
		}
		mountDir1 := filepath.Join(tmpDir, "m1")
		if err := os.MkdirAll(mountDir1, 0755); err != nil {
			t.Fatal(err)
		}
		mountDir2 := filepath.Join(tmpDir, "m2")
		if err := os.MkdirAll(mountDir2, 0755); err != nil {
			t.Fatal(err)
		}

		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.StringArrayVar(&sandboxMounts, "sandbox-mount", nil, "")
		flags.StringArrayVar(&sandboxPathRead, "sandbox-path-read", nil, "")

		args := []string{
			"--sandbox-mount", mountDir1 + ":/m1:ro",
			"--sandbox-mount", mountDir2 + ":/m2:rw",
			"--sandbox-mount", "tmpfs:/scratch",
			"--sandbox-path-read", dataDir,
			"--", "echo", "ok",
		}

		target, child, err := parseExecCommandLine(flags, args)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target != "echo" {
			t.Errorf("target = %q, want echo", target)
		}
		if len(child) != 1 || child[0] != "ok" {
			t.Errorf("child = %v, want ['ok']", child)
		}

		if len(sandboxMounts) != 3 {
			t.Fatalf("expected 3 mounts, got %d: %v", len(sandboxMounts), sandboxMounts)
		}
		if len(sandboxPathRead) != 1 || sandboxPathRead[0] != dataDir {
			t.Fatalf("expected comma path preserved in sandboxPathRead, got %v", sandboxPathRead)
		}

		// Verify resolution onto profile
		p, err := ResolveActiveProfile()
		if err != nil {
			t.Fatalf("ResolveActiveProfile: %v", err)
		}

		// Verify literal comma path in p.Paths.Read
		if !slices.Contains(p.Paths.Read, dataDir) {
			t.Errorf("p.Paths.Read missing %q: %v", dataDir, p.Paths.Read)
		}

		// Verify mounts
		var foundM1, foundM2, foundScratch bool
		for _, m := range p.Mounts {
			if m.Destination == "/m1" && m.Mode == "ro" {
				foundM1 = true
			}
			if m.Destination == "/m2" && m.Mode == "rw" {
				foundM2 = true
			}
			if m.Destination == "/scratch" && m.Type == "tmpfs" {
				foundScratch = true
			}
		}
		if !foundM1 {
			t.Error("missing /m1:ro mount")
		}
		if !foundM2 {
			t.Error("missing /m2:rw mount")
		}
		if !foundScratch {
			t.Error("missing tmpfs:/scratch mount")
		}
	})

	t.Run("non-existent bind mount source returns error", func(t *testing.T) {
		resetSandboxFlags()
		sandboxMounts = []string{"/non/existent/src/12345:/app:ro"}

		_, err := ResolveActiveProfile()
		if err == nil {
			t.Fatal("expected error for non-existent bind mount source, got nil")
		}
		if !strings.Contains(err.Error(), "does not exist on the host") {
			t.Errorf("error %q does not contain 'does not exist on the host'", err.Error())
		}
	})
}

func TestIsContainerSandboxDriverName(t *testing.T) {
	for _, drv := range []string{sandbox.DriverPodman, sandbox.DriverDocker, sandbox.DriverNerdctl, sandbox.DriverGVisor} {
		if !isContainerSandboxDriverName(drv) {
			t.Errorf("expected isContainerSandboxDriverName(%q) = true", drv)
		}
	}
	for _, drv := range []string{"", sandbox.DriverLandlock, sandbox.DriverSeatbelt, sandbox.DriverWindows, sandbox.DriverAuto} {
		if isContainerSandboxDriverName(drv) {
			t.Errorf("expected isContainerSandboxDriverName(%q) = false", drv)
		}
	}
}

func TestExecTimeoutPrecedenceAndExitMapping(t *testing.T) {
	t.Cleanup(resetDefaults)
	resetDefaults()
	timeoutFromEnv = false

	// Profile timeout (including sub-second) wins when --timeout was not explicitly provided.
	if got := resolveExecTimeout(500 * time.Millisecond); got != 500*time.Millisecond {
		t.Fatalf("resolveExecTimeout(500ms) = %v, want 500ms", got)
	}

	// Explicit --timeout overrides profile timeout.
	timeout = 12
	rootCmd.PersistentFlags().Lookup("timeout").Changed = true
	if got := resolveExecTimeout(500 * time.Millisecond); got != 12*time.Second {
		t.Fatalf("resolveExecTimeout explicit = %v, want 12s", got)
	}

	// TimedOut / DeadlineExceeded must map to ExitTimeout (5) even if ExitCode > 0.
	err := mapExecProcessResult(&sandbox.ExecResult{ExitCode: 1, TimedOut: true}, errors.New("killed"), nil)
	if se, ok := errors.AsType[*libkite.ScriptError](err); !ok || se.ExitCode != libkite.ExitTimeout {
		t.Fatalf("TimedOut result mapped to %T (%v), want ExitTimeout", err, err)
	}
	err = mapExecProcessResult(nil, context.DeadlineExceeded, context.DeadlineExceeded)
	if se, ok := errors.AsType[*libkite.ScriptError](err); !ok || se.ExitCode != libkite.ExitTimeout {
		t.Fatalf("DeadlineExceeded mapped to %T (%v), want ExitTimeout", err, err)
	}
}
