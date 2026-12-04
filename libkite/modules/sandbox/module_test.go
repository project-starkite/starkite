package sandbox

import (
	"runtime"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
	libsandbox "github.com/project-starkite/starkite/libkite/sandbox"
)

func newTestThread() *starlark.Thread {
	reg := libkite.NewRegistry(&libkite.ModuleConfig{})
	reg.Register(New())
	rt, err := libkite.NewTrusted(nil, libkite.WithRegistry(reg))
	if err != nil {
		panic(err)
	}
	return rt.NewThread("test")
}

func TestSandboxModule_LoadAndMetadata(t *testing.T) {
	m := New()
	if m.Name() != ModuleName {
		t.Errorf("m.Name() = %s, want %s", m.Name(), ModuleName)
	}

	dict, err := m.Load(&libkite.ModuleConfig{})
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	modVal, ok := dict[string(ModuleName)]
	if !ok {
		t.Fatalf("module %q not found in dict", ModuleName)
	}

	hasAttrs, ok := modVal.(starlark.HasAttrs)
	if !ok {
		t.Fatalf("module value does not implement HasAttrs: %T", modVal)
	}

	for _, attr := range []string{"config", "run_script", "list_drivers", "default_driver"} {
		v, err := hasAttrs.Attr(attr)
		if err != nil || v == nil {
			t.Errorf("missing module member %q", attr)
		}
	}
}

func TestSandboxModule_ListAndDefaultDrivers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sandbox execution drivers only available on linux")
	}
	m := New()
	dict, _ := m.Load(&libkite.ModuleConfig{})
	modVal := dict[string(ModuleName)].(starlark.HasAttrs)

	thread := newTestThread()

	// 1. list_drivers
	listFn, _ := modVal.Attr("list_drivers")
	listRes, err := starlark.Call(thread, listFn.(starlark.Callable), nil, nil)
	if err != nil {
		t.Fatalf("list_drivers() error: %v", err)
	}
	listVal, ok := listRes.(*starlark.List)
	if !ok {
		t.Fatalf("list_drivers() expected *starlark.List, got %T", listRes)
	}
	if listVal.Len() == 0 {
		t.Error("list_drivers() returned empty list")
	}

	// 2. default_driver
	defFn, _ := modVal.Attr("default_driver")
	defRes, err := starlark.Call(thread, defFn.(starlark.Callable), nil, nil)
	if err != nil {
		t.Fatalf("default_driver() error: %v", err)
	}
	defStr, ok := starlark.AsString(defRes)
	if !ok || defStr == "" {
		t.Errorf("default_driver() returned invalid string: %v", defRes)
	}
	t.Logf("Detected default driver: %s", defStr)
}

func TestSandboxModule_ConfigAndBoxExec(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sandbox execution drivers only available on linux")
	}
	m := New()
	dict, _ := m.Load(&libkite.ModuleConfig{})
	modVal := dict[string(ModuleName)].(starlark.HasAttrs)
	thread := newTestThread()

	configFn, _ := modVal.Attr("config")

	// Call sandbox.config(driver="default", memory="512MB", network="none")
	kwargs := []starlark.Tuple{
		{starlark.String("driver"), starlark.String("default")},
		{starlark.String("memory"), starlark.String("512MB")},
		{starlark.String("network"), starlark.String("none")},
		{starlark.String("mounts"), starlark.NewList([]starlark.Value{
			starlark.String("/tmp:/tmp:ro"),
		})},
	}

	boxVal, err := starlark.Call(thread, configFn.(starlark.Callable), nil, kwargs)
	if err != nil {
		t.Fatalf("sandbox.config() error: %v", err)
	}

	box, ok := boxVal.(*Sandbox)
	if !ok {
		t.Fatalf("sandbox.config() expected *Sandbox, got %T", boxVal)
	}

	if box.maxMemoryMB != 512 {
		t.Errorf("box.maxMemoryMB = %d, want 512", box.maxMemoryMB)
	}

	// Execute command via box.exec("echo", ["starlark-sandbox-test"])
	execFn, err := box.Attr("exec")
	if err != nil || execFn == nil {
		t.Fatalf("box.Attr('exec') error: %v", err)
	}

	execArgs := starlark.Tuple{
		starlark.String("echo"),
		starlark.NewList([]starlark.Value{starlark.String("starlark-sandbox-test")}),
	}

	resVal, err := starlark.Call(thread, execFn.(starlark.Callable), execArgs, nil)
	if err != nil {
		t.Fatalf("box.exec() error: %v", err)
	}

	res, ok := resVal.(*BoxExecResult)
	if !ok {
		t.Fatalf("box.exec() expected *BoxExecResult, got %T", resVal)
	}

	if !res.isOK() {
		if res.exitCode == 125 && (strings.Contains(res.errMsg, "no matching manifest for windows") || runtime.GOOS == "windows") {
			t.Skipf("sandbox execution skipped: host container driver cannot run Linux images on Windows: %s", res.errMsg)
		}
		t.Errorf("box.exec() failed: exit_code=%d, error=%s", res.exitCode, res.errMsg)
	}

	if !strings.Contains(res.stdout, "starlark-sandbox-test") {
		t.Errorf("stdout = %q, want 'starlark-sandbox-test'", res.stdout)
	}
}

func TestParseMemory(t *testing.T) {
	tests := []struct {
		input starlark.Value
		want  int64
	}{
		{starlark.MakeInt(256), 256},
		{starlark.String("512MB"), 512},
		{starlark.String("512m"), 512},
		{starlark.String("1GB"), 1024},
		{starlark.String("2G"), 2048},
		{starlark.String("100"), 100},
	}

	for _, tt := range tests {
		got, err := parseMemory(tt.input)
		if err != nil {
			t.Errorf("parseMemory(%v) error: %v", tt.input, err)
			continue
		}
		if got != tt.want {
			t.Errorf("parseMemory(%v) = %d, want %d", tt.input, got, tt.want)
		}
	}
}

func TestSandboxModule_NoExecAndAllowedExecPaths(t *testing.T) {
	m := New()
	dict, _ := m.Load(&libkite.ModuleConfig{})
	modVal := dict[string(ModuleName)].(starlark.HasAttrs)
	thread := newTestThread()

	configFn, _ := modVal.Attr("config")

	kwargs := []starlark.Tuple{
		{starlark.String("driver"), starlark.String("default")},
		{starlark.String("no_exec"), starlark.True},
		{starlark.String("allowed_exec_paths"), starlark.NewList([]starlark.Value{
			starlark.String("/usr/bin/git"),
			starlark.String("/bin/echo"),
		})},
	}

	boxVal, err := starlark.Call(thread, configFn.(starlark.Callable), nil, kwargs)
	if err != nil {
		t.Fatalf("sandbox.config() error: %v", err)
	}

	box, ok := boxVal.(*Sandbox)
	if !ok {
		t.Fatalf("expected *Sandbox, got %T", boxVal)
	}

	if !box.noExec {
		t.Errorf("expected box.noExec = true")
	}
	if len(box.allowedExecPaths) != 2 || box.allowedExecPaths[0] != "/usr/bin/git" || box.allowedExecPaths[1] != "/bin/echo" {
		t.Errorf("unexpected box.allowedExecPaths: %v", box.allowedExecPaths)
	}

	noExecAttr, err := box.Attr("no_exec")
	if err != nil || noExecAttr != starlark.True {
		t.Errorf("box.Attr('no_exec') = %v (err=%v), want True", noExecAttr, err)
	}
}

func TestSandbox_PermissionsEnforcement(t *testing.T) {
	mod := New()
	dict, err := mod.Load(&libkite.ModuleConfig{})
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	sbMod := dict["sandbox"].(starlark.HasAttrs)
	cfgFn, _ := sbMod.Attr("config")

	// 1. deny-all blocks sandbox.config
	denyChecker, err := libkite.NewPermissionChecker(libkite.DenyAllPermissions())
	if err != nil {
		t.Fatal(err)
	}
	denyThread := &starlark.Thread{Name: "deny-test"}
	libkite.SetPermissions(denyThread, denyChecker)

	if _, err := starlark.Call(denyThread, cfgFn, nil, nil); err == nil {
		t.Fatal("expected sandbox.config() to fail under deny-all permissions")
	}

	// 2. network="host" requires http.client
	execOnlyChecker, err := libkite.NewPermissionChecker(&libkite.PermissionConfig{
		Allow:   []string{"os.exec"},
		Default: libkite.DefaultDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	execThread := &starlark.Thread{Name: "exec-only"}
	libkite.SetPermissions(execThread, execOnlyChecker)

	if _, err := starlark.Call(execThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("network"), starlark.String("host")},
	}); err == nil {
		t.Fatal("expected sandbox.config(network='host') to fail without http.client permission")
	}

	// 3. network="loopback" also requires http.client
	if _, err := starlark.Call(execThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("network"), starlark.String("loopback")},
	}); err == nil {
		t.Fatal("expected sandbox.config(network='loopback') to fail without http.client permission")
	}

	// 4. tmpfs mount outside /tmp requires fs read/write
	if _, err := starlark.Call(execThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("mounts"), starlark.NewList([]starlark.Value{
			starlark.String("tmpfs:/var/secret:rw"),
		})},
	}); err == nil {
		t.Fatal("expected sandbox.config(mounts=['tmpfs:/var/secret:rw']) to fail without fs permission")
	}

	// 5. malformed mounts/env/timeout/memory are rejected strictly
	badThread := newTestThread()
	if _, err := starlark.Call(badThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("mounts"), starlark.String("not-a-list")},
	}); err == nil {
		t.Fatal("expected error for non-list mounts")
	}
	if _, err := starlark.Call(badThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("mounts"), starlark.NewList([]starlark.Value{starlark.String("malformed-entry")})},
	}); err == nil {
		t.Fatal("expected error for malformed mount entry")
	}
	if _, err := starlark.Call(badThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("env"), starlark.MakeInt(123)},
	}); err == nil {
		t.Fatal("expected error for non-collection env")
	}
	if _, err := starlark.Call(badThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("timeout"), starlark.String("not-a-duration")},
	}); err == nil {
		t.Fatal("expected error for invalid timeout")
	}
	if _, err := starlark.Call(badThread, cfgFn, nil, []starlark.Tuple{
		{starlark.String("memory"), starlark.String("-10MB")},
	}); err == nil {
		t.Fatal("expected error for negative memory")
	}
}

func TestSandboxEnvAndMountAcceptStruct(t *testing.T) {
	envStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"MODE": starlark.String("test"),
	})
	envList, err := parseEnvValue(envStruct, "sandbox.config")
	if err != nil {
		t.Fatalf("parseEnvValue(struct) failed: %v", err)
	}
	if len(envList) != 1 || envList[0] != "MODE=test" {
		t.Fatalf("unexpected envList: %v", envList)
	}

	mntStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"type": starlark.String("tmpfs"),
		"dest": starlark.String("/tmp"),
		"mode": starlark.String("rw"),
	})
	mounts, err := parseMountElems([]starlark.Value{mntStruct})
	if err != nil {
		t.Fatalf("parseMountElems(struct) failed: %v", err)
	}
	if len(mounts) != 1 || mounts[0].Destination != "/tmp" {
		t.Fatalf("unexpected mounts: %+v", mounts)
	}
}

func TestParseMountElems_WindowsDriveSpecs(t *testing.T) {
	mounts, err := parseMountElems([]starlark.Value{
		starlark.String(`C:\work:C:\work:rw`),
		starlark.String(`tmpfs:C:\scratch:ro`),
	})
	if err != nil {
		t.Fatalf("parseMountElems failed on Windows drive specs: %v", err)
	}
	if len(mounts) != 2 {
		t.Fatalf("expected 2 mounts, got %d", len(mounts))
	}
	if mounts[0].Source != `C:\work` || mounts[0].Destination != `C:\work` || mounts[0].Mode != libsandbox.MountRW {
		t.Errorf("unexpected bind mount: %+v", mounts[0])
	}
	if mounts[1].Type != libsandbox.MountTmpfs || mounts[1].Destination != `C:\scratch` || mounts[1].Mode != libsandbox.MountRO {
		t.Errorf("unexpected tmpfs mount: %+v", mounts[1])
	}
}

func TestParseMemory_UnitsAndErrors(t *testing.T) {
	got, err := parseMemory(starlark.String("512KB"))
	if err != nil || got != 1 {
		t.Errorf("parseMemory(512KB) = (%d, %v), want (1, nil)", got, err)
	}
	for _, bad := range []starlark.Value{
		starlark.String(""),
		starlark.String("   "),
		starlark.String("-1MB"),
		starlark.String("99999999999999999GB"),
	} {
		if _, err := parseMemory(bad); err == nil {
			t.Errorf("expected parseMemory(%v) to fail", bad)
		}
	}
}
