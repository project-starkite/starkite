package ssh

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	gossh "golang.org/x/crypto/ssh"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/fleet"
)

func testClient(t *testing.T, ts *TestServer, opts ...func(*SSHClient)) *SSHClient {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)
	c := &SSHClient{
		hosts:             []string{host},
		port:              port,
		user:              "testuser",
		timeout:           5 * time.Second,
		maxRetries:        0,
		hostKeyCheck:      false,
		keepAliveInterval: 0,
		execPolicy:        "linear",
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func TestExecPasswordAuth(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "hello\n", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "secret"
	})

	result, err := c.execOnHost("127.0.0.1", "echo hello")
	if err != nil {
		t.Fatalf("execOnHost: %v", err)
	}

	stdout := mustAttr(t, result, "stdout")
	if stdout != "hello\n" {
		t.Errorf("stdout = %q, want %q", stdout, "hello\n")
	}
	code := mustAttrInt(t, result, "code")
	if code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
}

func TestExecPublicKeyAuth(t *testing.T) {
	ts := newTestServerForTest(t)
	keyPath, pubKey := clientKeyForTest(t)
	ts.AddAuthorizedKey(pubKey)
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "key-ok\n", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.keyFile = keyPath
	})

	result, err := c.execOnHost("127.0.0.1", "whoami")
	if err != nil {
		t.Fatalf("execOnHost: %v", err)
	}

	stdout := mustAttr(t, result, "stdout")
	if stdout != "key-ok\n" {
		t.Errorf("stdout = %q, want %q", stdout, "key-ok\n")
	}
}

func TestExecNonZeroExit(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "", "error\n", 42
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	result, err := c.execOnHost("127.0.0.1", "fail")
	if err != nil {
		t.Fatalf("execOnHost: %v", err)
	}

	code := mustAttrInt(t, result, "code")
	if code != 42 {
		t.Errorf("code = %d, want 42", code)
	}

	stderr := mustAttr(t, result, "stderr")
	if stderr != "error\n" {
		t.Errorf("stderr = %q, want %q", stderr, "error\n")
	}
}

func TestExecStderr(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "out\n", "err\n", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	result, err := c.execOnHost("127.0.0.1", "test")
	if err != nil {
		t.Fatalf("execOnHost: %v", err)
	}

	stdout := mustAttr(t, result, "stdout")
	stderr := mustAttr(t, result, "stderr")
	if stdout != "out\n" {
		t.Errorf("stdout = %q, want %q", stdout, "out\n")
	}
	if stderr != "err\n" {
		t.Errorf("stderr = %q, want %q", stderr, "err\n")
	}
}

func TestExecConcurrent(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "ok\n", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
		c.hosts = []string{"127.0.0.1", "127.0.0.1", "127.0.0.1"}
		c.execPolicy = "concurrent"
	})

	result, err := c.execConcurrent("test")
	if err != nil {
		t.Fatalf("execConcurrent: %v", err)
	}

	list, ok := result.(*starlark.List)
	if !ok {
		t.Fatal("result should be a *starlark.List")
	}
	if list.Len() != 3 {
		t.Errorf("list.Len() = %d, want 3", list.Len())
	}
}

func TestSCPUpload(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")

	// Create local file to upload
	content := []byte("upload test content")
	localPath := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(localPath, content, 0644); err != nil {
		t.Fatal(err)
	}

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	n, err := c.scpUploadToHost("127.0.0.1", localPath, "/remote/file.txt", "0644")
	if err != nil {
		t.Fatalf("scpUploadToHost: %v", err)
	}

	if n != int64(len(content)) {
		t.Errorf("transferred %d bytes, want %d", n, len(content))
	}

	uploaded := ts.Uploaded("/remote/file.txt")
	if uploaded == nil {
		t.Fatal("server should have received upload")
	}
	if !bytes.Equal(uploaded.Content, content) {
		t.Errorf("uploaded content = %q, want %q", uploaded.Content, content)
	}
}

func TestSCPDownload(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")
	ts.AddFile("/remote/data.txt", []byte("download content"), "0644")

	localPath := filepath.Join(t.TempDir(), "downloaded.txt")

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	n, err := c.scpDownloadFromHost("127.0.0.1", "/remote/data.txt", localPath)
	if err != nil {
		t.Fatalf("scpDownloadFromHost: %v", err)
	}

	if n != int64(len("download content")) {
		t.Errorf("transferred %d bytes, want %d", n, len("download content"))
	}

	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "download content" {
		t.Errorf("downloaded content = %q, want %q", got, "download content")
	}
}

func TestSCPUploadLargeFile(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")

	// 1MB file
	content := bytes.Repeat([]byte("x"), 1024*1024)
	localPath := filepath.Join(t.TempDir(), "large.bin")
	if err := os.WriteFile(localPath, content, 0644); err != nil {
		t.Fatal(err)
	}

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	n, err := c.scpUploadToHost("127.0.0.1", localPath, "/remote/large.bin", "0644")
	if err != nil {
		t.Fatalf("scpUploadToHost: %v", err)
	}

	if n != int64(len(content)) {
		t.Errorf("transferred %d bytes, want %d", n, len(content))
	}

	uploaded := ts.Uploaded("/remote/large.bin")
	if uploaded == nil {
		t.Fatal("server should have received upload")
	}
	if len(uploaded.Content) != len(content) {
		t.Errorf("uploaded size = %d, want %d", len(uploaded.Content), len(content))
	}
}

func TestSCPDownloadNotFound(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")

	localPath := filepath.Join(t.TempDir(), "notfound.txt")

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
	})

	_, err := c.scpDownloadFromHost("127.0.0.1", "/nonexistent", localPath)
	if err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
}

func TestAuthFailure(t *testing.T) {
	// Prevent falling through to SSH-agent auth on dev machines with
	// SSH_AUTH_SOCK set — the test server accepts any key when no
	// authorized_keys are configured, so agent auth would succeed and
	// defeat the point of the test.
	t.Setenv("SSH_AUTH_SOCK", "")

	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "correct")

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "wrong"
	})

	_, err := c.dialHost("127.0.0.1")
	if err == nil {
		t.Fatal("expected auth failure, got nil")
	}
}

func TestKeepalive(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "pass")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "ok\n", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "pass"
		c.keepAliveInterval = 100 * time.Millisecond
		c.keepAliveMax = 3
	})

	// dialHostWithRetry calls startKeepalive on success
	client, err := c.dialHostWithRetry("127.0.0.1")
	if err != nil {
		t.Fatalf("dialHostWithRetry: %v", err)
	}
	defer client.Close()

	// Hold connection open long enough for several keepalive rounds
	time.Sleep(350 * time.Millisecond)

	// Connection should still be alive — run a session to prove it
	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession after keepalive: %v", err)
	}
	session.Close()
}

// --- test helpers ---

func mustAttr(t *testing.T, val starlark.Value, name string) string {
	t.Helper()
	ha, ok := val.(starlark.HasAttrs)
	if !ok {
		t.Fatalf("value does not have attrs")
	}
	v, err := ha.Attr(name)
	if err != nil {
		t.Fatalf("Attr(%q): %v", name, err)
	}
	s, ok := starlark.AsString(v)
	if !ok {
		t.Fatalf("Attr(%q) is not a string: %v", name, v)
	}
	return s
}

func mustAttrInt(t *testing.T, val starlark.Value, name string) int {
	t.Helper()
	ha, ok := val.(starlark.HasAttrs)
	if !ok {
		t.Fatalf("value does not have attrs")
	}
	v, err := ha.Attr(name)
	if err != nil {
		t.Fatalf("Attr(%q): %v", name, err)
	}
	i, err := starlark.AsInt32(v)
	if err != nil {
		t.Fatalf("Attr(%q) is not an int: %v", name, v)
	}
	return i
}

func TestSSHConfigWithFleet(t *testing.T) {
	mod := New()
	fl := fleet.New([]fleet.Resource{
		{ID: "node-1", Name: "node-1", Address: "10.0.1.10", Kind: "host"},
		{ID: "node-2", Name: "node-2", Address: "10.0.1.11", Kind: "host"},
	})

	authDict := starlark.NewDict(1)
	authDict.SetKey(starlark.String("user"), starlark.String("deploy"))

	thread := &starlark.Thread{Name: "test-ssh-fleet"}
	val, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("fleet"), fl},
		{starlark.String("auth"), authDict},
	})
	if err != nil {
		t.Fatalf("ssh.config with fleet failed: %v", err)
	}

	client := val.(*SSHClient)
	if len(client.hosts) != 2 || client.hosts[0] != "10.0.1.10" || client.hosts[1] != "10.0.1.11" {
		t.Fatalf("unexpected client hosts: %v", client.hosts)
	}
	if client.fleet == nil || client.fleet.Resources()[0].Name != "node-1" {
		t.Fatalf("unexpected client fleet: %v", client.fleet)
	}

	// Test fleet attribute on client
	fleetAttr, err := client.Attr("fleet")
	if err != nil || fleetAttr == starlark.None {
		t.Fatalf("expected fleet attribute on client, got %v (err: %v)", fleetAttr, err)
	}
}

func TestSSHConfigWithHostsShortcut(t *testing.T) {
	mod := New()
	thread := &starlark.Thread{Name: "test-ssh-hosts"}

	authDict := starlark.NewDict(1)
	authDict.SetKey(starlark.String("user"), starlark.String("root"))

	// 1. hosts as list
	val1, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String("192.168.1.5")})},
		{starlark.String("auth"), authDict},
	})
	if err != nil {
		t.Fatal(err)
	}
	c1 := val1.(*SSHClient)
	if len(c1.hosts) != 1 || c1.hosts[0] != "192.168.1.5" {
		t.Fatalf("unexpected hosts list result: %v", c1.hosts)
	}
	if c1.fleet == nil || len(c1.fleet.Resources()) != 1 {
		t.Fatalf("expected synthesized fleet from hosts list, got %v", c1.fleet)
	}

	// 2. hosts as single string shortcut
	val2, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("192.168.1.6")},
	})
	if err != nil {
		t.Fatal(err)
	}
	c2 := val2.(*SSHClient)
	if len(c2.hosts) != 1 || c2.hosts[0] != "192.168.1.6" {
		t.Fatalf("unexpected single host result: %v", c2.hosts)
	}
}

func TestSSHConfigExecMaxWorkers(t *testing.T) {
	mod := New()
	thread := &starlark.Thread{Name: "test-ssh-workers"}

	val, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String("10.0.0.1"), starlark.String("10.0.0.2")})},
		{starlark.String("exec_max_workers"), starlark.MakeInt(16)},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := val.(*SSHClient)
	if client.execMaxWorkers != 16 {
		t.Fatalf("expected execMaxWorkers=16, got %d", client.execMaxWorkers)
	}

	attrVal, err := client.Attr("exec_max_workers")
	if err != nil {
		t.Fatal(err)
	}
	if i, ok := attrVal.(starlark.Int); !ok || i.String() != "16" {
		t.Fatalf("expected exec_max_workers attribute to be 16, got %v", attrVal)
	}
}

func TestSSHExecOneShot(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "oneshot-ok\n", "", 0
	})

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)

	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	execBuiltin := dict["ssh"].(starlark.HasAttrs)
	execFn, err := execBuiltin.Attr("exec")
	if err != nil || execFn == nil {
		t.Fatalf("failed to get ssh.exec builtin: %v", err)
	}

	thread := &starlark.Thread{Name: "test-ssh-exec-oneshot"}
	res, err := starlark.Call(thread, execFn, starlark.Tuple{starlark.String("whoami")}, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String(host)},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("password"), starlark.String("secret")},
		{starlark.String("host_key_check"), starlark.False},
	})
	if err != nil {
		t.Fatalf("ssh.exec error: %v", err)
	}

	list, ok := res.(*starlark.List)
	if !ok || list.Len() != 1 {
		t.Fatalf("expected 1 result from ssh.exec, got %v", res)
	}
	stdout := mustAttr(t, list.Index(0), "stdout")
	if stdout != "oneshot-ok\n" {
		t.Errorf("stdout = %q, want %q", stdout, "oneshot-ok\n")
	}
}

func TestSSHExecBatchStopOnError(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	var executed []string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executed = append(executed, cmd)
		if cmd == "cmd2" {
			return "", "err2", 1
		}
		return "out:" + cmd, "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "secret"
	})

	thread := &starlark.Thread{Name: "test-batch"}
	val, err := c.exec(thread, nil, nil, []starlark.Tuple{
		{starlark.String("commands"), starlark.NewList([]starlark.Value{starlark.String("cmd1"), starlark.String("cmd2"), starlark.String("cmd3")})},
		{starlark.String("exec_on_error"), starlark.String("stop")},
	})
	if err != nil {
		t.Fatal(err)
	}

	list := val.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 host result, got %d", list.Len())
	}
	batchRes := list.Index(0).(starlark.HasAttrs)
	okVal, _ := batchRes.Attr("ok")
	if okVal != starlark.False {
		t.Errorf("batch result ok should be false")
	}
	stoppedEarly, _ := batchRes.Attr("stopped_early")
	if stoppedEarly != starlark.True {
		t.Errorf("batch result stopped_early should be true")
	}
	stepsVal, _ := batchRes.Attr("steps")
	steps := stepsVal.(*starlark.List)
	if steps.Len() != 2 {
		t.Fatalf("expected 2 steps executed before stopping, got %d", steps.Len())
	}
	if len(executed) != 2 || executed[0] != "cmd1" || executed[1] != "cmd2" {
		t.Fatalf("unexpected executed commands: %v", executed)
	}
}

func TestSSHExecBatchContinueOnError(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	var executed []string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executed = append(executed, cmd)
		if cmd == "cmd2" {
			return "", "err2", 1
		}
		return "out:" + cmd, "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.password = "secret"
	})

	thread := &starlark.Thread{Name: "test-batch-continue"}
	val, err := c.exec(thread, nil, nil, []starlark.Tuple{
		{starlark.String("commands"), starlark.NewList([]starlark.Value{starlark.String("cmd1"), starlark.String("cmd2"), starlark.String("cmd3")})},
		{starlark.String("exec_on_error"), starlark.String("continue")},
	})
	if err != nil {
		t.Fatal(err)
	}

	list := val.(*starlark.List)
	batchRes := list.Index(0).(starlark.HasAttrs)
	okVal, _ := batchRes.Attr("ok")
	if okVal != starlark.False {
		t.Errorf("batch result ok should be false")
	}
	stoppedEarly, _ := batchRes.Attr("stopped_early")
	if stoppedEarly != starlark.False {
		t.Errorf("batch result stopped_early should be false")
	}
	stepsVal, _ := batchRes.Attr("steps")
	steps := stepsVal.(*starlark.List)
	if steps.Len() != 3 {
		t.Fatalf("expected 3 steps executed, got %d", steps.Len())
	}
	if len(executed) != 3 {
		t.Fatalf("unexpected executed commands count: %v", executed)
	}
}

func TestSSHExecOneShotWithCommands(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	var executed []string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executed = append(executed, cmd)
		return "res:" + cmd, "", 0
	})

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)

	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	execBuiltin := dict["ssh"].(starlark.HasAttrs)
	execFn, err := execBuiltin.Attr("exec")
	if err != nil || execFn == nil {
		t.Fatalf("failed to get ssh.exec builtin: %v", err)
	}

	thread := &starlark.Thread{Name: "test-ssh-exec-commands"}
	res, err := starlark.Call(thread, execFn, nil, []starlark.Tuple{
		{starlark.String("commands"), starlark.NewList([]starlark.Value{starlark.String("echo a"), starlark.String("echo b")})},
		{starlark.String("hosts"), starlark.String(host)},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("password"), starlark.String("secret")},
		{starlark.String("host_key_check"), starlark.False},
		{starlark.String("exec_on_error"), starlark.String("stop")},
	})
	if err != nil {
		t.Fatalf("ssh.exec error: %v", err)
	}

	list, ok := res.(*starlark.List)
	if !ok || list.Len() != 1 {
		t.Fatalf("expected 1 host batch result, got %v", res)
	}
	batch := list.Index(0).(starlark.HasAttrs)
	okVal, _ := batch.Attr("ok")
	if okVal != starlark.True {
		t.Errorf("batch ok should be true")
	}
	stepsVal, _ := batch.Attr("steps")
	steps := stepsVal.(*starlark.List)
	if steps.Len() != 2 {
		t.Fatalf("expected 2 step results, got %d", steps.Len())
	}
	if len(executed) != 2 {
		t.Fatalf("expected 2 commands executed, got %d", len(executed))
	}
}

func TestSSHExecWithFleetClient(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "fleet-exec-ok\n", "", 0
	})

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)

	testFleet := fleet.New([]fleet.Resource{
		{ID: "node1", Name: "node1", Kind: "host", Address: host},
	})

	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	configBuiltin := dict["ssh"].(starlark.HasAttrs)
	configFn, _ := configBuiltin.Attr("config")

	authDict := starlark.NewDict(2)
	authDict.SetKey(starlark.String("user"), starlark.String("testuser"))
	authDict.SetKey(starlark.String("password"), starlark.String("secret"))

	thread := &starlark.Thread{Name: "test-ssh-fleet-exec"}
	clientVal, err := starlark.Call(thread, configFn, nil, []starlark.Tuple{
		{starlark.String("fleet"), testFleet},
		{starlark.String("auth"), authDict},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("host_key_check"), starlark.False},
	})
	if err != nil {
		t.Fatalf("ssh.config error: %v", err)
	}

	client := clientVal.(*SSHClient)
	res, err := client.exec(thread, nil, starlark.Tuple{starlark.String("uptime")}, nil)
	if err != nil {
		t.Fatalf("client.exec error: %v", err)
	}

	list := res.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	stdout := mustAttr(t, list.Index(0), "stdout")
	if stdout != "fleet-exec-ok\n" {
		t.Errorf("stdout = %q, want %q", stdout, "fleet-exec-ok\n")
	}
}

func TestSSHExecOneShotDualArgs(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "secret")
	var executedCmd string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executedCmd = cmd
		return "dual-ok\n", "", 0
	})

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)

	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	execBuiltin := dict["ssh"].(starlark.HasAttrs)
	execFn, _ := execBuiltin.Attr("exec")

	thread := &starlark.Thread{Name: "test-ssh-dual-args"}
	res, err := starlark.Call(thread, execFn, starlark.Tuple{
		starlark.String("git"),
		starlark.NewList([]starlark.Value{starlark.String("commit"), starlark.String("-m"), starlark.String("hello world")}),
	}, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String(host)},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("password"), starlark.String("secret")},
		{starlark.String("host_key_check"), starlark.False},
	})
	if err != nil {
		t.Fatalf("ssh.exec error: %v", err)
	}

	list := res.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	if executedCmd != `git commit -m "hello world"` {
		t.Errorf("executed command = %q, want %q", executedCmd, `git commit -m "hello world"`)
	}
}

func TestSSHTryExecFailure(t *testing.T) {
	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	sshMod := dict["ssh"].(starlark.HasAttrs)
	tryExecFn, err := sshMod.Attr("try_exec")
	if err != nil || tryExecFn == nil {
		t.Fatalf("failed to get ssh.try_exec builtin: %v", err)
	}

	thread := &starlark.Thread{Name: "test-try-exec-fail"}
	// Target an unreachable address with 0 retries and 50ms timeout for instant fail
	res, err := starlark.Call(thread, tryExecFn, starlark.Tuple{starlark.String("whoami")}, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(65534)},
		{starlark.String("user"), starlark.String("nonexistent")},
		{starlark.String("timeout"), starlark.String("50ms")},
		{starlark.String("max_retries"), starlark.MakeInt(0)},
		{starlark.String("host_key_check"), starlark.False},
	})
	if err != nil {
		t.Fatalf("try_exec should not raise Go error: %v", err)
	}

	result, ok := res.(starlark.HasAttrs)
	if !ok {
		t.Fatalf("expected Result implementing HasAttrs from try_exec, got %v", res)
	}
	okAttr, _ := result.Attr("ok")
	if okAttr != starlark.False {
		t.Errorf("try_exec ok should be False on connection failure")
	}
	errAttr, _ := result.Attr("error")
	if errAttr == nil || errAttr == starlark.None || errAttr.(starlark.String) == "" {
		t.Errorf("try_exec error should contain error message")
	}
}

func TestSSHExecValidationErrors(t *testing.T) {
	c := &SSHClient{hosts: []string{"127.0.0.1"}}
	thread := &starlark.Thread{Name: "test-validation"}

	// 1. Invalid exec_on_error
	_, err := c.exec(thread, nil, nil, []starlark.Tuple{
		{starlark.String("commands"), starlark.NewList([]starlark.Value{starlark.String("cmd1")})},
		{starlark.String("exec_on_error"), starlark.String("invalid_policy")},
	})
	if err == nil {
		t.Errorf("expected error for invalid exec_on_error")
	}

	// 2. Non-string item in commands list
	_, err = c.exec(thread, nil, nil, []starlark.Tuple{
		{starlark.String("commands"), starlark.NewList([]starlark.Value{starlark.MakeInt(123)})},
	})
	if err == nil {
		t.Errorf("expected error for non-string item in commands")
	}
}

func TestSSHConfigJumpHostSettings(t *testing.T) {
	mod := New()
	thread := &starlark.Thread{Name: "test-jump-config"}

	authDict := starlark.NewDict(1)
	authDict.SetKey(starlark.String("user"), starlark.String("pi"))

	jumpDict := starlark.NewDict(4)
	jumpDict.SetKey(starlark.String("host"), starlark.String("bastion.lan"))
	jumpDict.SetKey(starlark.String("user"), starlark.String("vladimir"))
	jumpDict.SetKey(starlark.String("port"), starlark.MakeInt(2222))
	jumpDict.SetKey(starlark.String("key"), starlark.String("/tmp/bastion_key"))

	val, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.5")},
		{starlark.String("auth"), authDict},
		{starlark.String("jump"), jumpDict},
	})
	if err != nil {
		t.Fatal(err)
	}

	client := val.(*SSHClient)
	if client.jumpHost != "bastion.lan" {
		t.Errorf("jumpHost = %q, want %q", client.jumpHost, "bastion.lan")
	}
	if client.jumpUser != "vladimir" {
		t.Errorf("jumpUser = %q, want %q", client.jumpUser, "vladimir")
	}
	if client.jumpPort != 2222 {
		t.Errorf("jumpPort = %d, want 2222", client.jumpPort)
	}
	if client.jumpKeyFile != "/tmp/bastion_key" {
		t.Errorf("jumpKeyFile = %q, want /tmp/bastion_key", client.jumpKeyFile)
	}

	jumpAttr, _ := client.Attr("jump")
	jumpSt, ok := jumpAttr.(*starlarkstruct.Struct)
	if !ok {
		t.Fatalf("jump attr is not struct: %v", jumpAttr)
	}
	uVal, _ := jumpSt.Attr("user")
	if s, ok := uVal.(starlark.String); !ok || string(s) != "vladimir" {
		t.Errorf("jump.user attr = %v, want vladimir", uVal)
	}
}

func TestSSHCopyIdBasic(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("pi", "secret")
	var executedCmd string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executedCmd = cmd
		return "", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.user = "pi"
		c.password = "secret"
	})

	kp, err := GenerateKeyPair("ed25519", 0, "test-copy-id")
	if err != nil {
		t.Fatal(err)
	}

	thread := &starlark.Thread{Name: "test-copy-id"}
	val, err := c.copyId(thread, nil, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp.PublicKey)},
	})
	if err != nil {
		t.Fatalf("copyId failed: %v", err)
	}

	list := val.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	res := list.Index(0).(starlark.HasAttrs)
	okVal, _ := res.Attr("ok")
	if okVal != starlark.True {
		t.Errorf("expected ok=True")
	}

	if !strings.Contains(executedCmd, "authorized_keys") {
		t.Errorf("expected command to reference authorized_keys, got: %q", executedCmd)
	}
}

func TestSSHCopyIdWithSudoDefaultsToConnectedUserHome(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("pi", "secret")
	var executedCmd string
	ts.HandleExec(func(cmd string) (string, string, int) {
		executedCmd = cmd
		return "", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.user = "pi"
		c.password = "secret"
	})

	kp, err := GenerateKeyPair("ed25519", 0, "test-copy-id-sudo")
	if err != nil {
		t.Fatal(err)
	}

	thread := &starlark.Thread{Name: "test-copy-id-sudo"}
	val, err := c.copyId(thread, nil, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp.PublicKey)},
		{starlark.String("sudo"), starlark.Bool(true)},
	})
	if err != nil {
		t.Fatalf("copyId with sudo failed: %v", err)
	}

	list := val.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}

	if !strings.HasPrefix(executedCmd, "sudo sh -c") {
		t.Errorf("expected sudo command, got: %q", executedCmd)
	}
	if !strings.Contains(executedCmd, "getent passwd pi") {
		t.Errorf("expected command to resolve ~pi via getent passwd, got: %q", executedCmd)
	}
	if !strings.Contains(executedCmd, "chown -R pi:pi") {
		t.Errorf("expected command to chown to pi:pi, got: %q", executedCmd)
	}
}

func TestSSHCopyIdFromFile(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("pi", "secret")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "", "", 0
	})

	c := testClient(t, ts, func(c *SSHClient) {
		c.user = "pi"
		c.password = "secret"
	})

	tmpDir := t.TempDir()
	pubFile := filepath.Join(tmpDir, "id_test.pub")
	kp, _ := GenerateKeyPair("ed25519", 0, "from-file")
	if err := os.WriteFile(pubFile, []byte(kp.PublicKey), 0644); err != nil {
		t.Fatal(err)
	}

	thread := &starlark.Thread{Name: "test-copy-id-file"}
	val, err := c.copyId(thread, nil, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(pubFile)},
	})
	if err != nil {
		t.Fatalf("copyId with file path failed: %v", err)
	}

	list := val.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	res := list.Index(0).(starlark.HasAttrs)
	okVal, _ := res.Attr("ok")
	if okVal != starlark.True {
		t.Errorf("expected ok=True")
	}
}

func TestSSHCopyIdInvalidKey(t *testing.T) {
	c := &SSHClient{hosts: []string{"127.0.0.1"}}
	thread := &starlark.Thread{Name: "test-copy-id-invalid"}

	_, err := c.copyId(thread, nil, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String("invalid-key-data")},
	})
	if err == nil {
		t.Error("expected error for invalid key")
	}
}

func TestSSHCopyIdOneShotModule(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("pi", "secret")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "", "", 0
	})

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)

	kp, _ := GenerateKeyPair("ed25519", 0, "oneshot")

	mod := New()
	dict, err := mod.Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	copyIdFn := dict["ssh"].(starlark.HasAttrs)
	fn, err := copyIdFn.Attr("copy_id")
	if err != nil || fn == nil {
		t.Fatalf("failed to get ssh.copy_id builtin: %v", err)
	}

	thread := &starlark.Thread{Name: "test-ssh-copy-id-oneshot"}
	res, err := starlark.Call(thread, fn, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp.PublicKey)},
		{starlark.String("hosts"), starlark.String(host)},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("user"), starlark.String("pi")},
		{starlark.String("password"), starlark.String("secret")},
		{starlark.String("host_key_check"), starlark.False},
	})
	if err != nil {
		t.Fatalf("ssh.copy_id error: %v", err)
	}

	list := res.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	item := list.Index(0).(starlark.HasAttrs)
	okVal, _ := item.Attr("ok")
	if okVal != starlark.True {
		t.Errorf("expected ok=True")
	}
}

func TestSSHConfigStructuredAuthAndJump(t *testing.T) {
	mod := New()
	thread := &starlark.Thread{Name: "test-structured-config"}

	authDict := starlark.NewDict(4)
	authDict.SetKey(starlark.String("user"), starlark.String("pi"))
	authDict.SetKey(starlark.String("key"), starlark.String("~/.ssh/id_ed25519"))
	authDict.SetKey(starlark.String("use_agent"), starlark.True)
	authDict.SetKey(starlark.String("prompt"), starlark.True)

	jumpDict := starlark.NewDict(3)
	jumpDict.SetKey(starlark.String("host"), starlark.String("jump.corp.net"))
	jumpDict.SetKey(starlark.String("user"), starlark.String("vladimir"))
	jumpDict.SetKey(starlark.String("port"), starlark.MakeInt(2222))

	val, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.5")},
		{starlark.String("auth"), authDict},
		{starlark.String("jump"), jumpDict},
	})
	if err != nil {
		t.Fatal(err)
	}

	client := val.(*SSHClient)
	if client.user != "pi" {
		t.Errorf("user = %q, want 'pi'", client.user)
	}
	if client.keyFile != "~/.ssh/id_ed25519" {
		t.Errorf("keyFile = %q, want '~/.ssh/id_ed25519'", client.keyFile)
	}
	if !client.useAgent {
		t.Errorf("useAgent = %v, want true", client.useAgent)
	}
	if !client.prompt {
		t.Errorf("prompt = %v, want true", client.prompt)
	}
	if client.jumpHost != "jump.corp.net" {
		t.Errorf("jumpHost = %q, want 'jump.corp.net'", client.jumpHost)
	}
	if client.jumpUser != "vladimir" {
		t.Errorf("jumpUser = %q, want 'vladimir'", client.jumpUser)
	}
	if client.jumpPort != 2222 {
		t.Errorf("jumpPort = %d, want 2222", client.jumpPort)
	}

	// Verify client.auth struct attribute
	authVal, _ := client.Attr("auth")
	if authVal == nil {
		t.Fatal("expected client.auth attribute")
	}
	userVal, _ := authVal.(*starlarkstruct.Struct).Attr("user")
	if userVal != starlark.String("pi") {
		t.Errorf("auth.user = %v, want 'pi'", userVal)
	}

	// Verify client.jump struct attribute
	jumpVal, _ := client.Attr("jump")
	if jumpVal == nil {
		t.Fatal("expected client.jump attribute")
	}
	hostVal, _ := jumpVal.(*starlarkstruct.Struct).Attr("host")
	if hostVal != starlark.String("jump.corp.net") {
		t.Errorf("jump.host = %v, want 'jump.corp.net'", hostVal)
	}
}

func TestSSHUseAgentWithoutSocket(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	c := &SSHClient{
		hosts:    []string{"127.0.0.1"},
		port:     22,
		user:     "pi",
		useAgent: true,
	}

	_, err := c.buildSSHConfig()
	if err == nil {
		t.Error("expected error when use_agent=True and SSH_AUTH_SOCK is empty")
	}
}

func TestSSHEncryptedKeyWithPassphrase(t *testing.T) {
	// Generate an encrypted key
	kp, err := GenerateKeyPairWithOptions(KeyGenOptions{
		Type:       "ed25519",
		Passphrase: "my-secret-pass",
		Comment:    "encrypted-test",
	})
	if err != nil {
		t.Fatal(err)
	}

	tmpFile := filepath.Join(t.TempDir(), "id_ed25519_enc")
	if err := os.WriteFile(tmpFile, []byte(kp.PrivateKey), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Build SSHClient with correct passphrase
	c := &SSHClient{
		hosts:         []string{"127.0.0.1"},
		port:          22,
		user:          "pi",
		keyFile:       tmpFile,
		keyPassphrase: "my-secret-pass",
	}
	cfg, err := c.buildSSHConfig()
	if err != nil {
		t.Fatalf("unexpected error parsing encrypted key with passphrase: %v", err)
	}
	if len(cfg.Auth) != 1 {
		t.Fatalf("expected 1 auth method, got %d", len(cfg.Auth))
	}

	// 2. Build SSHClient without passphrase and prompt=false (default: should return clear error)
	cNoPass := &SSHClient{
		hosts:   []string{"127.0.0.1"},
		port:    22,
		user:    "pi",
		keyFile: tmpFile,
	}
	_, err = cNoPass.buildSSHConfig()
	if err == nil {
		t.Error("expected error parsing encrypted key without passphrase")
	} else if !strings.Contains(err.Error(), "passphrase protected") {
		t.Errorf("error = %q, want 'passphrase protected'", err.Error())
	}

	// 3. Build SSHClient with prompt=true in non-terminal (should report non-terminal error)
	cAskPass := &SSHClient{
		hosts:   []string{"127.0.0.1"},
		port:    22,
		user:    "pi",
		keyFile: tmpFile,
		prompt:  true,
	}
	_, err = cAskPass.buildSSHConfig()
	if err == nil {
		t.Error("expected error when prompt=True in non-terminal")
	} else if !strings.Contains(err.Error(), "standard input is not a terminal") {
		t.Errorf("error = %q, want 'standard input is not a terminal'", err.Error())
	}
}

func TestSSHEncryptedKeyWithUseAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test skipped on windows")
	}
	// Create dummy unix socket with short path for Darwin limit
	sockFile := fmt.Sprintf("ag_%d.sock", time.Now().UnixNano())
	sockPath := filepath.Join(os.TempDir(), sockFile)
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		l.Close()
		os.Remove(sockPath)
	}()
	t.Setenv("SSH_AUTH_SOCK", sockPath)

	kp, err := GenerateKeyPairWithOptions(KeyGenOptions{
		Type:       "ed25519",
		Passphrase: "my-secret-pass",
		Comment:    "encrypted-test",
	})
	if err != nil {
		t.Fatal(err)
	}

	tmpFile := filepath.Join(t.TempDir(), "id_ed25519_enc")
	if err := os.WriteFile(tmpFile, []byte(kp.PrivateKey), 0600); err != nil {
		t.Fatal(err)
	}

	// Client specifies use_agent=True, encrypted key on disk, prompt=False
	c := &SSHClient{
		hosts:    []string{"127.0.0.1"},
		port:     22,
		user:     "pi",
		keyFile:  tmpFile,
		useAgent: true,
		prompt:   false,
	}

	cfg, err := c.buildSSHConfig()
	if err != nil {
		t.Fatalf("expected buildSSHConfig to succeed delegating to agent, got error: %v", err)
	}
	if len(cfg.Auth) != 1 {
		t.Fatalf("expected 1 auth method (agent callback), got %d", len(cfg.Auth))
	}
}

func TestSSHOneShotRejectsFleetAndJump(t *testing.T) {
	mod := New()
	thread := &starlark.Thread{Name: "test-oneshot-rejections"}

	// 1. ssh.exec rejects fleet
	_, err := mod.sshExec(thread, starlark.NewBuiltin("ssh.exec", nil), starlark.Tuple{starlark.String("uptime")}, []starlark.Tuple{
		{starlark.String("fleet"), starlark.None},
	})
	if err == nil || !strings.Contains(err.Error(), "'fleet' parameter is not supported") {
		t.Errorf("expected error rejecting fleet on ssh.exec, got %v", err)
	}

	// 2. ssh.exec rejects jump
	_, err = mod.sshExec(thread, starlark.NewBuiltin("ssh.exec", nil), starlark.Tuple{starlark.String("uptime")}, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.1")},
		{starlark.String("jump_host"), starlark.String("bastion")},
	})
	if err == nil || !strings.Contains(err.Error(), "bastion/jump host routing is not supported") {
		t.Errorf("expected error rejecting jump on ssh.exec, got %v", err)
	}

	// 3. ssh.copy_id rejects fleet
	_, err = mod.sshCopyId(thread, starlark.NewBuiltin("ssh.copy_id", nil), nil, []starlark.Tuple{
		{starlark.String("fleet"), starlark.None},
	})
	if err == nil || !strings.Contains(err.Error(), "'fleet' parameter is not supported") {
		t.Errorf("expected error rejecting fleet on ssh.copy_id, got %v", err)
	}

	// 4. ssh.copy_id rejects jump
	_, err = mod.sshCopyId(thread, starlark.NewBuiltin("ssh.copy_id", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.1")},
		{starlark.String("jump_host"), starlark.String("bastion")},
	})
	if err == nil || !strings.Contains(err.Error(), "bastion/jump host routing is not supported") {
		t.Errorf("expected error rejecting jump on ssh.copy_id, got %v", err)
	}
}

func TestSSHKeyscanBasic(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	mod := New()
	thread := &starlark.Thread{Name: "test-keyscan"}

	res, err := mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String("127.0.0.1")})},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("timeout"), starlark.String("2s")},
	})
	if err != nil {
		t.Fatalf("ssh.keyscan failed: %v", err)
	}

	list, ok := res.(*starlark.List)
	if !ok {
		t.Fatalf("expected starlark.List, got %T", res)
	}
	if list.Len() != 1 {
		t.Fatalf("expected 1 host key, got %d", list.Len())
	}

	hk, ok := list.Index(0).(*starlarkstruct.Struct)
	if !ok {
		t.Fatalf("expected starlarkstruct.Struct, got %T", list.Index(0))
	}

	hostVal, _ := hk.Attr("host")
	if s, ok := starlark.AsString(hostVal); !ok || s != "127.0.0.1" {
		t.Errorf("host = %v, want '127.0.0.1'", hostVal)
	}

	portVal, _ := hk.Attr("port")
	if p, ok := portVal.(starlark.Int); !ok {
		t.Errorf("port is not int: %v", portVal)
	} else if pi, _ := p.Int64(); int(pi) != ts.Port() {
		t.Errorf("port = %d, want %d", pi, ts.Port())
	}

	typeVal, _ := hk.Attr("type")
	if s, ok := starlark.AsString(typeVal); !ok || s != "ssh-ed25519" {
		t.Errorf("type = %v, want 'ssh-ed25519'", typeVal)
	}

	pubVal, _ := hk.Attr("public_key")
	expectedPub := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(ts.hostSigner.PublicKey())))
	if s, ok := starlark.AsString(pubVal); !ok || s != expectedPub {
		t.Errorf("public_key = %v, want %s", pubVal, expectedPub)
	}

	fpVal, _ := hk.Attr("fingerprint")
	expectedFp := gossh.FingerprintSHA256(ts.hostSigner.PublicKey())
	if s, ok := starlark.AsString(fpVal); !ok || s != expectedFp {
		t.Errorf("fingerprint = %v, want %s", fpVal, expectedFp)
	}

	lineVal, _ := hk.Attr("line")
	if s, ok := starlark.AsString(lineVal); !ok || !strings.Contains(s, "ssh-ed25519") {
		t.Errorf("line = %v, want string containing ssh-ed25519", lineVal)
	}

	hashedVal, _ := hk.Attr("hashed_line")
	if s, ok := starlark.AsString(hashedVal); !ok || !strings.HasPrefix(s, "|1|") {
		t.Errorf("hashed_line = %v, want prefix '|1|'", hashedVal)
	}
}

func TestSSHKeyscanWithSaveAndDeduplication(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	tempFile := filepath.Join(t.TempDir(), "known_hosts")

	mod := New()
	thread := &starlark.Thread{Name: "test-keyscan-save"}

	// 1. Initial scan with save=True
	_, err = mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("save"), starlark.Bool(true)},
		{starlark.String("path"), starlark.String(tempFile)},
	})
	if err != nil {
		t.Fatalf("first keyscan failed: %v", err)
	}

	data1, err := os.ReadFile(tempFile)
	if err != nil {
		t.Fatalf("failed to read created known_hosts: %v", err)
	}
	lines1 := strings.Split(strings.TrimSpace(string(data1)), "\n")
	if len(lines1) != 1 {
		t.Fatalf("expected 1 line in known_hosts, got %d", len(lines1))
	}

	// 2. Second scan with save=True (idempotency check)
	_, err = mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("save"), starlark.Bool(true)},
		{starlark.String("path"), starlark.String(tempFile)},
	})
	if err != nil {
		t.Fatalf("second keyscan failed: %v", err)
	}

	data2, err := os.ReadFile(tempFile)
	if err != nil {
		t.Fatalf("failed to read known_hosts: %v", err)
	}
	lines2 := strings.Split(strings.TrimSpace(string(data2)), "\n")
	if len(lines2) != 1 {
		t.Errorf("expected deduplication to maintain 1 line, got %d", len(lines2))
	}
}

func TestSSHKeyscanConflictDetection(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	tempFile := filepath.Join(t.TempDir(), "known_hosts")
	// Pre-populate with a conflicting bogus key
	bogusLine := fmt.Sprintf("[%s]:%d ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBogusBogusBogusBogusBogusBogusBogusBogus\n", "127.0.0.1", ts.Port())
	if err := os.WriteFile(tempFile, []byte(bogusLine), 0644); err != nil {
		t.Fatalf("failed to write bogus known_hosts: %v", err)
	}

	mod := New()
	thread := &starlark.Thread{Name: "test-keyscan-conflict"}

	_, err = mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("save"), starlark.Bool(true)},
		{starlark.String("path"), starlark.String(tempFile)},
	})
	if err == nil || !strings.Contains(err.Error(), "host key conflict") {
		t.Errorf("expected host key conflict error, got %v", err)
	}
}

func TestSSHKeyscanClientMethod(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	mod := New()
	thread := &starlark.Thread{Name: "test-client-keyscan"}

	authDict := starlark.NewDict(1)
	authDict.SetKey(starlark.String("user"), starlark.String("testuser"))

	val, err := mod.sshConfig(thread, starlark.NewBuiltin("ssh.config", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String("127.0.0.1")})},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("auth"), authDict},
	})
	if err != nil {
		t.Fatalf("ssh.config failed: %v", err)
	}

	client := val.(*SSHClient)
	res, err := client.keyscan(thread, starlark.NewBuiltin("ssh.client.keyscan", nil), nil, nil)
	if err != nil {
		t.Fatalf("client.keyscan failed: %v", err)
	}

	list, ok := res.(*starlark.List)
	if !ok || list.Len() != 1 {
		t.Fatalf("expected 1 host key from client.keyscan, got %v", res)
	}
}

func TestSSHKeyscanSpecificAlgorithmAndErrors(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	mod := New()
	thread := &starlark.Thread{Name: "test-keyscan-algos"}

	// 1. Valid specific algorithm
	res, err := mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("type"), starlark.String("ed25519")},
	})
	if err != nil {
		t.Fatalf("keyscan with type=ed25519 failed: %v", err)
	}
	if res.(*starlark.List).Len() != 1 {
		t.Fatalf("expected 1 key")
	}

	// 2. Unsupported algorithm
	_, err = mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("type"), starlark.String("dsa")},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported key algorithm") {
		t.Errorf("expected unsupported key algorithm error, got %v", err)
	}

	// 3. Unreachable port
	_, err = mod.sshKeyscan(thread, starlark.NewBuiltin("ssh.keyscan", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(1)}, // Closed port
		{starlark.String("timeout"), starlark.String("200ms")},
	})
	if err == nil {
		t.Errorf("expected connection error for closed port")
	}
}

func TestSSHKeyCheckAcceptedAndRejected(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	// 1. Generate two separate keypairs
	kp1, err := GenerateKeyPair("ed25519", 0, "test1")
	if err != nil {
		t.Fatal(err)
	}
	kp2, err := GenerateKeyPair("ed25519", 0, "test2")
	if err != nil {
		t.Fatal(err)
	}

	pk2, _, _, _, err := gossh.ParseAuthorizedKey([]byte(kp2.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	// Add only kp2 to server's authorizedKeys so server restricts auth
	ts.AddAuthorizedKey(pk2)

	mod := New()
	thread := &starlark.Thread{Name: "test-key-check"}

	// 2. Check kp1 -> should NOT be accepted
	res, err := mod.sshKeyCheck(thread, starlark.NewBuiltin("ssh.key_check", nil), nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp1.PublicKey)},
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("host_key_check"), starlark.Bool(false)},
	})
	if err != nil {
		t.Fatalf("ssh.key_check failed: %v", err)
	}

	list := res.(*starlark.List)
	if list.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", list.Len())
	}
	s := list.Index(0).(*starlarkstruct.Struct)
	accVal, _ := s.Attr("accepted")
	if b, ok := accVal.(starlark.Bool); !ok || bool(b) {
		t.Errorf("expected accepted=false for uninstalled key, got %v", accVal)
	}
	okVal, _ := s.Attr("ok")
	if b, ok := okVal.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected ok=true for completed check, got %v", okVal)
	}

	// 3. Add kp1 to server's authorizedKeys
	pk1, _, _, _, err := gossh.ParseAuthorizedKey([]byte(kp1.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	ts.AddAuthorizedKey(pk1)

	// 4. Check kp1 again -> should be accepted!
	res2, err := mod.sshKeyCheck(thread, starlark.NewBuiltin("ssh.key_check", nil), nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp1.PublicKey)},
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("host_key_check"), starlark.Bool(false)},
	})
	if err != nil {
		t.Fatalf("ssh.key_check failed: %v", err)
	}
	s2 := res2.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	accVal2, _ := s2.Attr("accepted")
	if b, ok := accVal2.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected accepted=true for installed key, got %v", accVal2)
	}
	fpVal2, _ := s2.Attr("fingerprint")
	if fpStr, ok := starlark.AsString(fpVal2); !ok || fpStr != kp1.Fingerprint {
		t.Errorf("fingerprint = %v, want %s", fpVal2, kp1.Fingerprint)
	}
}

func TestSSHKeyCheckClientMethod(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	kp, err := GenerateKeyPair("ed25519", 0, "client-test")
	if err != nil {
		t.Fatal(err)
	}
	pk, _, _, _, _ := gossh.ParseAuthorizedKey([]byte(kp.PublicKey))
	ts.AddAuthorizedKey(pk)

	thread := &starlark.Thread{Name: "test-client-key-check"}

	client := &SSHClient{
		hosts:        []string{"127.0.0.1"},
		port:         ts.Port(),
		user:         "testuser",
		timeout:      2 * time.Second,
		hostKeyCheck: false,
	}

	res, err := client.keyCheck(thread, starlark.NewBuiltin("ssh.client.key_check", nil), starlark.Tuple{starlark.String(kp.PublicKey)}, nil)
	if err != nil {
		t.Fatalf("client.key_check failed: %v", err)
	}
	s := res.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	accVal, _ := s.Attr("accepted")
	if b, ok := accVal.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected accepted=true from client.key_check, got %v", accVal)
	}
}

func TestSSHCopyIdWithKeyCheckOptimization(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	kp, err := GenerateKeyPair("ed25519", 0, "copy-check")
	if err != nil {
		t.Fatal(err)
	}
	pk, _, _, _, _ := gossh.ParseAuthorizedKey([]byte(kp.PublicKey))
	// Pre-authorize the key on the server
	ts.AddAuthorizedKey(pk)

	thread := &starlark.Thread{Name: "test-copy-id-check"}
	client := &SSHClient{
		hosts:        []string{"127.0.0.1"},
		port:         ts.Port(),
		user:         "testuser",
		timeout:      2 * time.Second,
		hostKeyCheck: false,
	}

	// 1. With key_check=True (default), should bypass prompt and return ALREADY INSTALLED
	res, err := client.copyId(thread, starlark.NewBuiltin("ssh.client.copy_id", nil), starlark.Tuple{starlark.String(kp.PublicKey)}, []starlark.Tuple{
		{starlark.String("key_check"), starlark.Bool(true)},
	})
	if err != nil {
		t.Fatalf("copy_id with key_check=True failed: %v", err)
	}

	resList := res.(*starlark.List)
	if resList.Len() != 1 {
		t.Fatalf("expected 1 result, got %d", resList.Len())
	}
	s := resList.Index(0).(*starlarkstruct.Struct)
	stdoutVal, _ := s.Attr("stdout")
	if stdoutStr, ok := starlark.AsString(stdoutVal); !ok || !strings.Contains(stdoutStr, "ALREADY INSTALLED") {
		t.Errorf("stdout = %v, expected string containing 'ALREADY INSTALLED'", stdoutVal)
	}
	okVal, _ := s.Attr("ok")
	if b, ok := okVal.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected ok=true for already installed key")
	}

	// 2. Also verify check_first=True alias
	resCheckFirst, err := client.copyId(thread, starlark.NewBuiltin("ssh.client.copy_id", nil), starlark.Tuple{starlark.String(kp.PublicKey)}, []starlark.Tuple{
		{starlark.String("check_first"), starlark.Bool(true)},
	})
	if err != nil {
		t.Fatalf("copy_id with check_first=True failed: %v", err)
	}
	sCheckFirst := resCheckFirst.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	stdoutVal2, _ := sCheckFirst.Attr("stdout")
	if stdoutStr, ok := starlark.AsString(stdoutVal2); !ok || !strings.Contains(stdoutStr, "ALREADY INSTALLED") {
		t.Errorf("stdout = %v, expected string containing 'ALREADY INSTALLED'", stdoutVal2)
	}
}

func TestSSHScanHostKeysAndCheckAuthorizedKeyNewNames(t *testing.T) {
	ts, err := NewTestServer()
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	if err := ts.Start(); err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}
	defer ts.Close()

	kp, err := GenerateKeyPair("ed25519", 0, "new-names-test")
	if err != nil {
		t.Fatal(err)
	}
	pk, _, _, _, _ := gossh.ParseAuthorizedKey([]byte(kp.PublicKey))
	ts.AddAuthorizedKey(pk)

	mod := New()
	thread := &starlark.Thread{Name: "test-new-names"}

	// 1. Test module-level ssh.scan_host_keys
	scanRes, err := mod.sshScanHostKeys(thread, starlark.NewBuiltin("ssh.scan_host_keys", nil), nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("timeout"), starlark.String("2s")},
	})
	if err != nil {
		t.Fatalf("ssh.scan_host_keys failed: %v", err)
	}
	scanList := scanRes.(*starlark.List)
	if scanList.Len() != 1 {
		t.Fatalf("expected 1 host key from scan_host_keys, got %d", scanList.Len())
	}

	// 2. Test module-level ssh.check_authorized_key
	checkRes, err := mod.sshCheckAuthorizedKey(thread, starlark.NewBuiltin("ssh.check_authorized_key", nil), nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp.PublicKey)},
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
		{starlark.String("port"), starlark.MakeInt(ts.Port())},
		{starlark.String("user"), starlark.String("testuser")},
		{starlark.String("host_key_check"), starlark.Bool(false)},
	})
	if err != nil {
		t.Fatalf("ssh.check_authorized_key failed: %v", err)
	}
	checkList := checkRes.(*starlark.List)
	if checkList.Len() != 1 {
		t.Fatalf("expected 1 check result, got %d", checkList.Len())
	}
	s := checkList.Index(0).(*starlarkstruct.Struct)
	accVal, _ := s.Attr("accepted")
	if b, ok := accVal.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected accepted=true from ssh.check_authorized_key, got %v", accVal)
	}

	// 3. Test client-level client.scan_host_keys and client.check_authorized_key
	client := &SSHClient{
		hosts:        []string{"127.0.0.1"},
		port:         ts.Port(),
		user:         "testuser",
		timeout:      2 * time.Second,
		hostKeyCheck: false,
	}

	clientScanRes, err := client.scanHostKeys(thread, starlark.NewBuiltin("ssh.client.scan_host_keys", nil), nil, nil)
	if err != nil {
		t.Fatalf("client.scan_host_keys failed: %v", err)
	}
	if clientScanRes.(*starlark.List).Len() != 1 {
		t.Fatalf("expected 1 host key from client.scan_host_keys, got %v", clientScanRes)
	}

	clientCheckRes, err := client.checkAuthorizedKey(thread, starlark.NewBuiltin("ssh.client.check_authorized_key", nil), starlark.Tuple{starlark.String(kp.PublicKey)}, nil)
	if err != nil {
		t.Fatalf("client.check_authorized_key failed: %v", err)
	}
	clientCheckStruct := clientCheckRes.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	clientAccVal, _ := clientCheckStruct.Attr("accepted")
	if b, ok := clientAccVal.(starlark.Bool); !ok || !bool(b) {
		t.Errorf("expected accepted=true from client.check_authorized_key, got %v", clientAccVal)
	}
}

func TestSSHConfig_DefaultsHostKeyCheckTrue(t *testing.T) {
	ts := newTestServerForTest(t)
	ts.AddPassword("testuser", "testpass")
	ts.HandleExec(func(cmd string) (string, string, int) {
		return "ok", "", 0
	})

	t.Setenv("HOME", t.TempDir())
	mod := New()
	thread := &starlark.Thread{Name: "test-host-key-default"}

	host, portStr, _ := net.SplitHostPort(ts.Addr())
	port, _ := strconv.Atoi(portStr)
	authDict := starlark.NewDict(2)
	_ = authDict.SetKey(starlark.String("user"), starlark.String("testuser"))
	_ = authDict.SetKey(starlark.String("password"), starlark.String("testpass"))

	val, err := mod.sshConfig(thread, nil, nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String(host)})},
		{starlark.String("port"), starlark.MakeInt(port)},
		{starlark.String("auth"), authDict},
		{starlark.String("max_retries"), starlark.MakeInt(0)},
	})
	if err != nil {
		t.Fatalf("ssh.config failed: %v", err)
	}
	client := val.(*SSHClient)
	if !client.hostKeyCheck {
		t.Fatal("expected ssh.config hostKeyCheck to default to true")
	}
	if !client.jumpHostKeyCheck {
		t.Fatal("expected ssh.config jumpHostKeyCheck to default to true")
	}

	_, execErr := client.exec(thread, nil, starlark.Tuple{starlark.String("echo hi")}, nil)
	if execErr == nil {
		t.Fatal("expected connection without known_hosts to fail when host_key_check defaults to true")
	}
}

func TestBuildSSHCommand_QuotesCwdEnvAndRejectsInvalidUser(t *testing.T) {
	cmd := buildSSHCommand("echo hi", "/tmp/dir'$(id)", map[string]string{
		"Z_KEY": "val'$(uname)",
		"A_KEY": "1;touch /tmp/pwn",
	}, true, "deploy")

	if !strings.HasPrefix(cmd, "sudo -u 'deploy' sh -c ") {
		t.Fatalf("expected sudo sh -c wrapper with quoted user, got %q", cmd)
	}
	if strings.Contains(cmd, `"val`) {
		t.Fatalf("env values must not use double quotes: %q", cmd)
	}

	c := &SSHClient{hosts: []string{"127.0.0.1"}}
	thread := &starlark.Thread{Name: "test-ssh-invalid-args"}

	if _, err := c.exec(thread, nil, starlark.Tuple{starlark.String("echo hi")}, []starlark.Tuple{
		{starlark.String("as_user"), starlark.String("alice;id")},
	}); err == nil || !strings.Contains(err.Error(), "invalid username") {
		t.Errorf("expected invalid username error, got %v", err)
	}

	badEnv := starlark.NewDict(1)
	_ = badEnv.SetKey(starlark.String("BAD=KEY"), starlark.String("val"))
	if _, err := c.exec(thread, nil, starlark.Tuple{starlark.String("echo hi")}, []starlark.Tuple{
		{starlark.String("env"), badEnv},
	}); err == nil || !strings.Contains(err.Error(), "invalid env variable name") {
		t.Errorf("expected invalid env variable error, got %v", err)
	}
}

func TestIsSafeUsername_RejectsDollarSign(t *testing.T) {
	if isSafeUsername("alice$id") {
		t.Error("expected isSafeUsername to reject '$'")
	}
	if isSafeUsername("$(whoami)") {
		t.Error("expected isSafeUsername to reject subshell syntax")
	}
	if !isSafeUsername("deploy_user-1.0") {
		t.Error("expected valid POSIX username to be accepted")
	}
}

func TestSCPReadLine_BoundsLength(t *testing.T) {
	oversized := bytes.Repeat([]byte("a"), maxSCPLineBytes+10)
	if _, err := readLine(bytes.NewReader(oversized)); err == nil || !strings.Contains(err.Error(), "exceeds maximum length") {
		t.Errorf("expected readLine length error, got %v", err)
	}

	valid := "0644 5 hello.txt\n"
	got, err := readLine(strings.NewReader(valid))
	if err != nil || got != "0644 5 hello.txt" {
		t.Errorf("readLine(valid) = (%q, %v), want (%q, nil)", got, err, "0644 5 hello.txt")
	}
}

func TestSSHPermissions_ScopedNetworkAndKeyReads(t *testing.T) {
	checker, err := libkite.NewPermissionChecker(&libkite.PermissionConfig{
		Allow:   libkite.SynthesizeNetworkRules([]string{"bastion"}),
		Default: libkite.DefaultDeny,
	})
	if err != nil {
		t.Fatalf("NewPermissionChecker: %v", err)
	}

	for _, tc := range []struct {
		mod, cat, fn, res string
	}{
		{"ssh", "connect", "config", "bastion"},
		{"ssh", "connect", "exec", "bastion:uname -a"},
		{"ssh", "connect", "exec", "bastion:cat /etc/os-release"},
		{"ssh", "transfer", "upload", "bastion:/tmp/a->/opt/b"},
	} {
		if err := checker.Check(tc.mod, tc.cat, tc.fn, tc.res); err != nil {
			t.Errorf("SynthesizeNetworkRules(bastion) should allow %s.%s(%s:%s): %v", tc.mod, tc.cat, tc.fn, tc.res, err)
		}
	}

	thread := &starlark.Thread{Name: "test-key-perm"}
	denyFS, err := libkite.NewPermissionChecker(&libkite.PermissionConfig{
		Allow:   []string{"ssh.*"},
		Deny:    []string{"fs.read"},
		Default: libkite.DefaultDeny,
	})
	if err != nil {
		t.Fatalf("NewPermissionChecker: %v", err)
	}
	libkite.SetPermissions(thread, denyFS)

	keyFile := filepath.Join(t.TempDir(), "id_test")
	_ = os.WriteFile(keyFile, []byte("dummy"), 0600)
	if _, err := resolvePublicKey(thread, keyFile, false); err == nil || !libkite.IsPermissionError(err) {
		t.Errorf("expected fs.read permission error from resolvePublicKey, got %v", err)
	}

	c := &SSHClient{
		thread:       thread,
		user:         "u",
		keyFile:      keyFile,
		hostKeyCheck: false,
	}
	if _, err := c.buildSSHConfig(); err == nil || !libkite.IsPermissionError(err) {
		t.Errorf("expected fs.read permission error from buildSSHConfig, got %v", err)
	}
}

func TestSSHConfigWithStructAuthJumpAndEnv(t *testing.T) {
	m := New()
	_, err := m.Load(&libkite.ModuleConfig{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	thread := &starlark.Thread{Name: "test-ssh-struct"}
	checker, err := libkite.NewPermissionChecker(libkite.AllowAllPermissions())
	if err != nil {
		t.Fatal(err)
	}
	libkite.SetPermissions(thread, checker)

	authStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"user":      starlark.String("deploy"),
		"use_agent": starlark.True,
	})
	jumpStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"host": starlark.String("bastion.internal"),
		"port": starlark.MakeInt(2222),
	})
	envStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"ENV": starlark.String("prod"),
	})

	cVal, err := m.sshConfig(thread, nil, nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.String("10.0.0.5")})},
		{starlark.String("auth"), authStruct},
		{starlark.String("jump"), jumpStruct},
		{starlark.String("env"), envStruct},
	})
	if err != nil {
		t.Fatalf("sshConfig(struct) failed: %v", err)
	}
	client := cVal.(*SSHClient)
	if client.user != "deploy" || client.jumpHost != "bastion.internal" || client.jumpPort != 2222 || client.defaultEnv["ENV"] != "prod" {
		t.Fatalf("unexpected SSHClient fields: user=%q jumpHost=%q jumpPort=%d env=%v", client.user, client.jumpHost, client.jumpPort, client.defaultEnv)
	}

	execFn, _ := client.Attr("exec")
	res, err := starlark.Call(thread, execFn, starlark.Tuple{starlark.String("env")}, []starlark.Tuple{
		{starlark.String("env"), starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{"PORT": starlark.String("8080")})},
	})
	if err != nil {
		t.Fatalf("client.exec(env=struct) failed: %v", err)
	}
	r0 := res.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	stdout, _ := r0.Attr("stdout")
	if !strings.Contains(string(stdout.(starlark.String)), "PORT=") {
		t.Fatalf("expected PORT= in dry-run output, got %v", stdout)
	}
}

func TestSSHStrictTimeoutAndTypes(t *testing.T) {
	m := New()
	if _, err := m.Load(&libkite.ModuleConfig{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	th := &starlark.Thread{Name: "test-ssh-strict"}
	checker, err := libkite.NewPermissionChecker(libkite.AllowAllPermissions())
	if err != nil {
		t.Fatal(err)
	}
	libkite.SetPermissions(th, checker)

	// Invalid hosts / env types must be rejected in ssh.config and ssh.exec.
	if _, err := m.sshConfig(th, nil, nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.NewList([]starlark.Value{starlark.MakeInt(123)})},
	}); err == nil {
		t.Fatal("expected error for non-string element in ssh.config hosts")
	}
	envBad := starlark.NewDict(1)
	_ = envBad.SetKey(starlark.String("K"), starlark.MakeInt(1))
	if _, err := m.sshConfig(th, nil, nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.5")},
		{starlark.String("env"), envBad},
	}); err == nil {
		t.Fatal("expected error for non-string env value in ssh.config")
	}
	if _, err := m.sshExec(th, nil, starlark.Tuple{starlark.String("uptime")}, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("10.0.0.5")},
		{starlark.String("env"), envBad},
	}); err == nil {
		t.Fatal("expected error for non-string env value in ssh.exec")
	}

	// client.check_authorized_key and client.scan_host_keys must fail on invalid timeout.
	cVal, err := m.sshConfig(th, nil, nil, []starlark.Tuple{
		{starlark.String("hosts"), starlark.String("127.0.0.1")},
	})
	if err != nil {
		t.Fatalf("sshConfig failed: %v", err)
	}
	client := cVal.(*SSHClient)

	kp, err := GenerateKeyPairWithOptions(KeyGenOptions{Type: "ed25519"})
	if err != nil {
		t.Fatalf("GenerateKeyPairWithOptions: %v", err)
	}
	checkFn, _ := client.Attr("check_authorized_key")
	if _, err := starlark.Call(th, checkFn, nil, []starlark.Tuple{
		{starlark.String("key"), starlark.String(kp.PublicKey)},
		{starlark.String("timeout"), starlark.String("not-a-duration")},
	}); err == nil || !strings.Contains(err.Error(), "invalid timeout") {
		t.Fatalf("expected invalid timeout error from check_authorized_key, got: %v", err)
	}

	scanFn, _ := client.Attr("scan_host_keys")
	if _, err := starlark.Call(th, scanFn, nil, []starlark.Tuple{
		{starlark.String("timeout"), starlark.String("bad-dur")},
	}); err == nil || !strings.Contains(err.Error(), "invalid timeout") {
		t.Fatalf("expected invalid timeout error from scan_host_keys, got: %v", err)
	}
}
