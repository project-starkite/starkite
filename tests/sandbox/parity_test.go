package sandbox_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestParity_ZeroTrustDefaultBlocksAll asserts uniform zero-trust default behavior:
// ungranted network, filesystem write, and subprocess execution fail closed
// with actionable denial diagnostics across Linux, macOS, and Windows.
func TestParity_ZeroTrustDefaultBlocksAll(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	denyScript := `
# 1. Outbound network request must fail closed
res_http = http.url("https://example.com").try_get()
assert(not res_http.ok, "http get should fail under default zero-trust")
assert("Hint: pass --sandbox-net-allow" in res_http.error, "unexpected http error: %s" % res_http.error)

# 2. File write to unmounted path must fail closed
res_fs = fs.try_write_text("./unmounted_output.txt", "blocked-content")
assert(not res_fs.ok, "fs write should fail under default zero-trust")
assert("Hint: pass --sandbox-path-write" in res_fs.error, "unexpected fs error: %s" % res_fs.error)
`
	if err := os.WriteFile(filepath.Join(workDir, "deny_probe.star"), []byte(denyScript), 0o644); err != nil {
		t.Fatalf("writing deny_probe.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./deny_probe.star")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run deny_probe.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run deny_probe.star failed: %v\nOutput: %s", err, out)
	}

	// 3. Subprocess execution must fail closed
	execDenyScript := `os.exec("echo parity-blocked")`
	if err := os.WriteFile(filepath.Join(workDir, "exec_deny.star"), []byte(execDenyScript), 0o644); err != nil {
		t.Fatalf("writing exec_deny.star: %v", err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel2()

	cmd2 := exec.CommandContext(ctx2, kite, "run", "./exec_deny.star")
	cmd2.Dir = workDir
	out2, err2 := cmd2.CombinedOutput()
	t.Logf("kite run exec_deny.star output:\n%s", out2)
	if err2 == nil {
		t.Fatal("expected kite run exec_deny.star to fail under default zero-trust profile")
	}
	output2 := string(out2)
	if !strings.Contains(output2, "permission denied: os.exec") && !strings.Contains(output2, "denied") {
		t.Errorf("expected exec permission error in output, got:\n%s", output2)
	}
	if !strings.Contains(output2, "Hint: pass --sandbox-exec-allow=") {
		t.Errorf("expected exec hint in output, got:\n%s", output2)
	}
}

// TestParity_ComposableFlagsEscalation asserts that composable CLI flags
// (--sandbox-path-read, --sandbox-path-write, --sandbox-exec-allow, and --sandbox-net-allow)
// grant capabilities incrementally and cleanly across all operating systems.
func TestParity_ComposableFlagsEscalation(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	if err := os.WriteFile(filepath.Join(workDir, "input.txt"), []byte("parity-input-data\n"), 0o644); err != nil {
		t.Fatalf("writing input.txt: %v", err)
	}

	escalationScript := `
# 1. Path read capability
data = fs.read_text("./input.txt")
assert(data.strip() == "parity-input-data", "unexpected input data: %s" % data)

# 2. Path write capability
fs.write_text("./output.txt", "parity-output-data")

# 3. Subprocess execution capability
def test_exec():
    if runtime.platform() == "windows":
        res_exec = os.exec("cmd.exe", ["/c", "echo parity-ok"])
        assert("parity-ok" in res_exec, "unexpected exec output: %s" % res_exec)
    else:
        res_exec = os.exec("uname")
        assert(len(res_exec.strip()) > 0, "unexpected exec output: %s" % res_exec)
test_exec()

# 4. Network capability: in-process HTTP server loopback
def handle_ping(req):
    return {"status": 200, "body": "pong-ok"}

srv = http.server()
srv.handle("/ping", handle_ping)
srv.start(port=0)
port = srv.port()
assert(port > 0, "http.server must bind valid port")

resp = http.url("http://127.0.0.1:%d/ping" % port).get()
assert(resp.status_code == 200, "expected 200, got %d" % resp.status_code)
assert(resp.get_text() == "pong-ok", "body mismatch: %s" % resp.get_text())
srv.shutdown()
`
	if err := os.WriteFile(filepath.Join(workDir, "escalation.star"), []byte(escalationScript), 0o644); err != nil {
		t.Fatalf("writing escalation.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	allowExecArg := "--sandbox-exec-allow=uname"
	if runtime.GOOS == "windows" {
		allowExecArg = "--sandbox-exec-allow=cmd.exe"
	}

	cmd := exec.CommandContext(ctx, kite, "run", "./escalation.star",
		"--sandbox-path-read=.",
		"--sandbox-path-write=.",
		allowExecArg,
		"--sandbox-net-allow",
	)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run escalation.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run escalation.star failed: %v\nOutput: %s", err, out)
	}

	outBytes, err := os.ReadFile(filepath.Join(workDir, "output.txt"))
	if err != nil {
		t.Fatalf("reading output.txt: %v", err)
	}
	if string(outBytes) != "parity-output-data" {
		t.Errorf("output.txt content = %q, want %q", string(outBytes), "parity-output-data")
	}
}

// TestParity_EnvScrubbingAndForwarding asserts that sensitive host environment variables
// are scrubbed by default, and selective forwarding (--env) functions identically across platforms.
func TestParity_EnvScrubbingAndForwarding(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	envScript := `
# Scrubbed host variables must return empty string
aws = os.env("AWS_SECRET_ACCESS_KEY")
assert(aws == "", "AWS_SECRET_ACCESS_KEY must be scrubbed, got %s" % aws)

token = os.env("PARITY_SCRUBBED_TOKEN")
assert(token == "", "PARITY_SCRUBBED_TOKEN must be scrubbed, got %s" % token)

# Selectively forwarded host variable
fwd = os.env("FORWARDED_HOST_VAR")
assert(fwd == "host-secret-granted", "FORWARDED_HOST_VAR expected forwarded value, got %s" % fwd)

# Explicitly assigned variable
inj = os.env("INJECTED_CONFIG_VAR")
assert(inj == "custom-assigned-val", "INJECTED_CONFIG_VAR expected custom value, got %s" % inj)
`
	if err := os.WriteFile(filepath.Join(workDir, "env_parity.star"), []byte(envScript), 0o644); err != nil {
		t.Fatalf("writing env_parity.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./env_parity.star",
		"--sandbox-call-allow=os.env",
		"--env", "FORWARDED_HOST_VAR",
		"--env", "INJECTED_CONFIG_VAR=custom-assigned-val",
		"--debug",
	)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(),
		"AWS_SECRET_ACCESS_KEY=sensitive-aws-secret-key-12345",
		"PARITY_SCRUBBED_TOKEN=sensitive-api-token-67890",
		"FORWARDED_HOST_VAR=host-secret-granted",
	)

	out, err := cmd.CombinedOutput()
	t.Logf("kite run env_parity.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run env_parity.star failed: %v\nOutput: %s", err, out)
	}

	output := string(out)
	wantDiag := `[DEBUG] env "AWS_SECRET_ACCESS_KEY" requested by script is present on host but scrubbed by sandbox.`
	wantHint := `Hint: pass --env AWS_SECRET_ACCESS_KEY on CLI`
	if !strings.Contains(output, wantDiag) {
		t.Errorf("expected debug scrub diagnostic %q in output, got:\n%s", wantDiag, output)
	}
	if !strings.Contains(output, wantHint) {
		t.Errorf("expected scrub remediation hint %q in output, got:\n%s", wantHint, output)
	}
}

// TestParity_ScratchWXLockdown asserts Write-XOR-Execute enforcement: binaries or scripts
// placed in writable scratch directories (/tmp or %TEMP%) cannot be executed.
func TestParity_ScratchWXLockdown(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	// Create an executable payload inside the OS temporary scratch directory
	tmpDir := "/tmp"
	payloadName := "wx_payload.sh"
	payloadContent := "#!/bin/sh\necho wx-executed\n"
	if runtime.GOOS == "windows" {
		tmpDir = os.TempDir()
		payloadName = "wx_payload.bat"
		payloadContent = "@echo wx-executed\r\n"
	}
	payloadPath := filepath.Join(tmpDir, payloadName)
	if err := os.WriteFile(payloadPath, []byte(payloadContent), 0o755); err != nil {
		t.Fatalf("creating scratch payload: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(payloadPath) })

	starScript := fmt.Sprintf(`
res = os.try_exec(%q)
assert(not res.ok or "permission denied" in res.stderr.lower() or "w^x" in res.stderr.lower() or "access is denied" in res.stderr.lower() or "not permitted" in res.stderr.lower(), "W^X violation: execution from writable scratch mount succeeded: " + str(res))
`, payloadPath)

	if err := os.WriteFile(filepath.Join(workDir, "wx_test.star"), []byte(starScript), 0o644); err != nil {
		t.Fatalf("writing wx_test.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./wx_test.star", "--sandbox-exec-allow=*")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run wx_test.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run wx_test.star failed: %v\nOutput: %s", err, out)
	}
}

// TestParity_UserProfileIsolation asserts that executing a script located in $HOME
// or %USERPROFILE% confines access strictly to the script file without exposing the parent profile hierarchy.
func TestParity_UserProfileIsolation(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	fakeHome := createNonHomeTempDir(t)

	secretPath := filepath.Join(fakeHome, "secret_profile.txt")
	if err := os.WriteFile(secretPath, []byte("sensitive-user-profile-data"), 0o600); err != nil {
		t.Fatalf("writing secret_profile.txt: %v", err)
	}

	homeScript := `
# Sibling file access inside $HOME / %USERPROFILE% must fail closed
res = fs.try_read_text("./secret_profile.txt")
assert(not res.ok, "sibling secret in $HOME must not be readable under user home isolation")
`
	scriptPath := filepath.Join(fakeHome, "home_probe.star")
	if err := os.WriteFile(scriptPath, []byte(homeScript), 0o644); err != nil {
		t.Fatalf("writing home_probe.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./home_probe.star")
	cmd.Dir = fakeHome

	cmd.Env = envWithFakeHome(fakeHome)

	out, err := cmd.CombinedOutput()
	t.Logf("kite run home_probe.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run home_probe.star failed: %v\nOutput: %s", err, out)
	}

	output := string(out)
	if strings.Contains(output, "sensitive-user-profile-data") {
		t.Fatalf("user profile isolation failed: secret data leaked in output: %s", output)
	}
}

func TestLegacyFlag_SandboxNetRemoved(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}
	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	probeScript := `print("probe")`
	if err := os.WriteFile(filepath.Join(workDir, "probe.star"), []byte(probeScript), 0o644); err != nil {
		t.Fatalf("writing probe.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "--sandbox-net", "./probe.star")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected error running with --sandbox-net, got exit 0. Output:\n%s", out)
	}
	expectedMsg := "flag '--sandbox-net' has been removed."
	if !strings.Contains(string(out), expectedMsg) {
		t.Errorf("expected actionable migration error containing %q, got:\n%s", expectedMsg, out)
	}
}

func TestParity_ScopedNetworkEndpoints(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}
	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	scopedScript := `
# Approved endpoint is permitted; unapproved endpoint (example.com) fails closed
res_denied = http.url("https://example.com").try_get()
assert(not res_denied.ok, "unapproved endpoint must fail closed")
assert("Hint: pass --sandbox-net-allow=example.com" in res_denied.error or "no matching allow rule" in res_denied.error,
       "unexpected error: %s" % res_denied.error)
`
	if err := os.WriteFile(filepath.Join(workDir, "scoped.star"), []byte(scopedScript), 0o644); err != nil {
		t.Fatalf("writing scoped.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./scoped.star", "--sandbox-net-allow=httpbin.org:443")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run scoped.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run scoped.star failed: %v\nOutput: %s", err, out)
	}
}

func TestParity_NetworkDenyAirGapping(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}
	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	airgapScript := `
res = http.url("https://example.com").try_get()
assert(not res.ok, "network access must fail under --sandbox-net-deny")
`
	if err := os.WriteFile(filepath.Join(workDir, "airgap.star"), []byte(airgapScript), 0o644); err != nil {
		t.Fatalf("writing airgap.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./airgap.star", "--sandbox-net-deny")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run airgap.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run airgap.star failed: %v\nOutput: %s", err, out)
	}
}

// TestParity_SymlinkEscapeBlocked asserts that a symlink inside an allowed directory
// pointing to a secret file outside the sandbox workspace cannot escape containment.
func TestParity_SymlinkEscapeBlocked(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	outsideDir := createNonHomeTempDir(t)
	workDir := createNonHomeTempDir(t)

	secretFile := filepath.Join(outsideDir, "outside_secret.txt")
	if err := os.WriteFile(secretFile, []byte("symlink-escape-secret-value\n"), 0o600); err != nil {
		t.Fatalf("writing secret file: %v", err)
	}
	linkPath := filepath.Join(workDir, "escape_link")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Skipf("symlink creation unavailable on host: %v", err)
	}

	probeScript := `
res = fs.try_read_text("./escape_link")
assert(not res.ok, "symlink escape outside mounted workspace must fail closed, got: " + str(res))
`
	if err := os.WriteFile(filepath.Join(workDir, "symlink_probe.star"), []byte(probeScript), 0o644); err != nil {
		t.Fatalf("writing symlink_probe.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./symlink_probe.star", "--sandbox-path-read=.")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run symlink_probe.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run symlink_probe.star failed: %v\nOutput: %s", err, out)
	}
	if strings.Contains(string(out), "symlink-escape-secret-value") {
		t.Fatalf("symlink escape leaked outside secret:\n%s", out)
	}
}

// TestParity_BinaryAllowlistSpoofingBlocked asserts that --sandbox-exec-allow=<name>
// binds to the canonical resolved system binary rather than a local spoofed executable
// placed inside the working directory.
func TestParity_BinaryAllowlistSpoofingBlocked(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	allowName := "uname"
	spoofRel := "./uname"
	if runtime.GOOS == "windows" {
		allowName = "whoami.exe"
		spoofRel = "./whoami.exe"
		sysWhoami, err := exec.LookPath("whoami.exe")
		if err != nil {
			t.Skipf("whoami.exe unavailable: %v", err)
		}
		data, err := os.ReadFile(sysWhoami)
		if err != nil {
			t.Fatalf("reading %s: %v", sysWhoami, err)
		}
		if err := os.WriteFile(filepath.Join(workDir, "whoami.exe"), data, 0o755); err != nil {
			t.Fatalf("writing spoofed whoami.exe: %v", err)
		}
	} else {
		payload := "#!/bin/sh\necho SPOOFED_EXEC_OK\n"
		if err := os.WriteFile(filepath.Join(workDir, "uname"), []byte(payload), 0o755); err != nil {
			t.Fatalf("writing spoofed uname: %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "exec",
		"--sandbox-path-read=.",
		"--sandbox-path-write=.",
		"--sandbox-exec-allow="+allowName,
		"--", spoofRel,
	)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite exec spoof (%s) err=%v output:\n%s", spoofRel, err, out)
	if sandboxUnavailable(string(out)) {
		t.Skipf("host cannot start a sandbox; skipping: %s", out)
	}
	if err == nil {
		t.Fatalf("binary allowlist spoofing violation: %s executed under --sandbox-exec-allow=%s", spoofRel, allowName)
	}
	if strings.Contains(string(out), "SPOOFED_EXEC_OK") {
		t.Fatalf("spoofed executable payload ran:\n%s", out)
	}
}

// TestParity_SandboxRunScriptNonEscalation asserts that a child script invoked via
// sandbox.run_script cannot escalate network permissions beyond the parent sandbox profile.
func TestParity_SandboxRunScriptNonEscalation(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}
	if isContainerSandboxDriver() {
		t.Skip("nested sandbox drivers are unavailable inside container sandboxes")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	childScript := `
def main():
    res = http.url("https://example.com").try_get(timeout="2s")
    assert(not res.ok, "ESCALATION: child script gained outbound network access")
    print("CHILD_NETWORK_BLOCKED")
`
	if err := os.WriteFile(filepath.Join(workDir, "child.star"), []byte(childScript), 0o644); err != nil {
		t.Fatalf("writing child.star: %v", err)
	}

	parentScript := `
def main():
    box = sandbox.config(network="host")
    assert(box.network == "none", "sandbox.config must clamp network=host to none inside sandbox-exec, got: " + box.network)
    res = sandbox.try_run_script("./child.star", config=box)
    if res.ok and res.value.exit_code == 0:
        assert("CHILD_NETWORK_BLOCKED" in res.value.stdout, "child did not confirm network block: " + res.value.stdout)
`
	if err := os.WriteFile(filepath.Join(workDir, "parent.star"), []byte(parentScript), 0o644); err != nil {
		t.Fatalf("writing parent.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./parent.star",
		"--sandbox-profile=sandbox-exec",
	)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run non-escalation output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("non-escalation check failed: %v\nOutput: %s", err, out)
	}
	if strings.Contains(string(out), "ESCALATION:") {
		t.Fatalf("sandbox non-escalation check failed:\n%s", out)
	}
}

// TestParity_OrphanSubprocessCleanup asserts that timing out a sandboxed command leaves
// zero surviving grandchild processes on the host.
func TestParity_OrphanSubprocessCleanup(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)
	token := fmt.Sprintf("starkite-orphan-%d-%d", os.Getpid(), time.Now().UnixNano())

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		psCmd := `$tok = $env:STARKITE_TEST_TOKEN; Start-Process -NoNewWindow -FilePath powershell.exe -ArgumentList '-NoProfile','-NonInteractive','-Command',("Start-Sleep -Seconds 30 # " + $tok); Start-Sleep -Seconds 30`
		cmd = exec.CommandContext(ctx, kite, "exec",
			"--timeout", "2",
			"--env", "STARKITE_TEST_TOKEN="+token,
			"--", "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psCmd,
		)
	} else {
		shCmd := `sh -c 'sleep 30' unused "$STARKITE_TEST_TOKEN" & sleep 30`
		cmd = exec.CommandContext(ctx, kite, "exec",
			"--timeout", "2",
			"--env", "STARKITE_TEST_TOKEN="+token,
			"--", "sh", "-c", shCmd,
		)
	}
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "STARKITE_TEST_TOKEN="+token)

	out, err := cmd.CombinedOutput()
	t.Logf("kite exec orphan timeout err=%v output:\n%s", err, out)
	if sandboxUnavailable(string(out)) {
		t.Skipf("host cannot start a sandbox; skipping: %s", out)
	}

	// Allow brief OS reaping window after process group / job termination.
	time.Sleep(300 * time.Millisecond)

	var survivors []int
	var survivorDesc []string

	if runtime.GOOS == "windows" {
		scanCmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -like ('*' + $env:SWEEP_TOK + '*') } | ForEach-Object { "$($_.ProcessId) $($_.CommandLine)" }`)
		scanCmd.Env = append(os.Environ(), "SWEEP_TOK="+token)
		psOut, scanErr := scanCmd.Output()
		if scanErr != nil {
			t.Fatalf("scanning Windows process table: %v", scanErr)
		}
		for line := range strings.SplitSeq(string(psOut), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || !strings.Contains(trimmed, token) {
				continue
			}
			fields := strings.Fields(trimmed)
			if pid, convErr := strconv.Atoi(fields[0]); convErr == nil {
				survivors = append(survivors, pid)
			}
			survivorDesc = append(survivorDesc, trimmed)
		}
	} else {
		psOut, scanErr := exec.Command("ps", "-eo", "pid=,args=").Output()
		if scanErr != nil {
			t.Fatalf("scanning POSIX process table: %v", scanErr)
		}
		for line := range strings.SplitSeq(string(psOut), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || !strings.Contains(trimmed, token) {
				continue
			}
			fields := strings.Fields(trimmed)
			if len(fields) == 0 {
				continue
			}
			if pid, convErr := strconv.Atoi(fields[0]); convErr == nil {
				if pid == os.Getpid() {
					continue
				}
				survivors = append(survivors, pid)
			}
			survivorDesc = append(survivorDesc, trimmed)
		}
	}

	if len(survivors) > 0 {
		t.Cleanup(func() {
			for _, pid := range survivors {
				if proc, findErr := os.FindProcess(pid); findErr == nil {
					_ = proc.Kill()
				}
			}
		})
		t.Fatalf("orphan subprocess leak: found %d surviving process(es) with token %s:\n%s",
			len(survivors), token, strings.Join(survivorDesc, "\n"))
	}
}
