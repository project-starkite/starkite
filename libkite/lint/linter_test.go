package lint_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/lint"
	"github.com/project-starkite/starkite/libkite/loader"
)

func parseScript(t *testing.T, filename, src string) *syntax.File {
	t.Helper()
	opts := &syntax.FileOptions{}
	f, err := opts.Parse(filename, []byte(src), 0)
	if err != nil {
		t.Fatalf("parse error on %s: %v", filename, err)
	}
	return f
}

func TestLinterL001_TopLevelMain(t *testing.T) {
	src := `def main():
    pass

main()
`
	file := parseScript(t, "test.star", src)
	diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

	found := false
	for _, d := range diags {
		if d.Code == lint.CodeTopLevelMain {
			found = true
			if d.Severity != lint.SeverityHint {
				t.Errorf("expected SeverityHint, got %v", d.Severity)
			}
			if !strings.Contains(d.Message, "skips its automatic main() invocation") {
				t.Errorf("unexpected message: %s", d.Message)
			}
		}
	}
	if !found {
		t.Errorf("expected L001 diagnostic, got %v", diags)
	}
}

func TestLinterL002_UncheckedTryResults(t *testing.T) {
	t.Run("discarded try_ call", func(t *testing.T) {
		src := `os.try_exec(["echo", "hi"])`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				found = true
				if d.Severity != lint.SeverityWarning {
					t.Errorf("expected SeverityWarning, got %v", d.Severity)
				}
				if !strings.Contains(d.Message, "result of try_ call is discarded") {
					t.Errorf("unexpected message: %s", d.Message)
				}
			}
		}
		if !found {
			t.Errorf("expected L002 for discarded try_, got %v", diags)
		}
	})

	t.Run("assigned but unchecked try_ call", func(t *testing.T) {
		src := `def main():
    res = os.try_exec(["echo", "hi"])
    print(res.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				found = true
				if !strings.Contains(d.Message, "read res.ok before res.value") {
					t.Errorf("unexpected message: %s", d.Message)
				}
			}
		}
		if !found {
			t.Errorf("expected L002 for unchecked try_, got %v", diags)
		}
	})

	t.Run("properly checked try_ call with ok passes", func(t *testing.T) {
		src := `def main():
    res = os.try_exec(["echo", "hi"])
    if res.ok:
        print(res.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				t.Errorf("unexpected L002 on checked try_ result: %v", d)
			}
		}
	})

	t.Run("properly checked try_ call with err passes", func(t *testing.T) {
		src := `def main():
    res = os.try_exec(["echo", "hi"])
    if res.err:
        print("failed")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				t.Errorf("unexpected L002 on checked try_ result: %v", d)
			}
		}
	})

	t.Run("scope isolation prevents cross-function collision", func(t *testing.T) {
		src := `def check_network():
    res = os.try_exec("ping", ["1.1.1.1"])
    if res.ok:
        print("online")

def bad_handler():
    res = os.try_exec("rm", ["/tmp/scratch"])
    print(res.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		foundBadHandlerWarning := false
		foundCheckNetworkWarning := false
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				if d.Range.Start.Line >= 6 {
					foundBadHandlerWarning = true
				} else {
					foundCheckNetworkWarning = true
				}
			}
		}

		if !foundBadHandlerWarning {
			t.Errorf("expected L002 in bad_handler, but it was suppressed by check_network")
		}
		if foundCheckNetworkWarning {
			t.Errorf("unexpected L002 in properly checked check_network")
		}
	})

	t.Run("reassignment after checked try_ call must still report new unchecked call", func(t *testing.T) {
		src := `def main():
    res = fs.try_read_text("a.txt")
    if res.ok:
        print(res.value)
    res = fs.try_read_text("b.txt")
    print(res.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		var l002Lines []int
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				l002Lines = append(l002Lines, d.Range.Start.Line)
			}
		}
		if len(l002Lines) != 1 || l002Lines[0] != 5 {
			t.Fatalf("expected single L002 at line 5 reassignment, got lines=%v (diags=%v)", l002Lines, diags)
		}
	})

	t.Run("overwritten unchecked try_ call is not cleared by later assignment check", func(t *testing.T) {
		src := `def main():
    res = fs.try_read_text("a.txt")
    res = fs.try_read_text("b.txt")
    if res.ok:
        print(res.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		var l002Lines []int
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				l002Lines = append(l002Lines, d.Range.Start.Line)
			}
		}
		if len(l002Lines) != 1 || l002Lines[0] != 2 {
			t.Fatalf("expected L002 on overwritten line 2 binding, got lines=%v (diags=%v)", l002Lines, diags)
		}
	})

	t.Run("Truth checks and if-else branch merges pass cleanly", func(t *testing.T) {
		src := `def main(flag):
    r1 = os.try_exec(["echo", "1"])
    if r1:
        print(r1.value)

    r2 = os.try_exec(["echo", "2"])
    if not r2:
        return

    r3 = os.try_exec(["echo", "3"])
    ok = bool(r3)
    print(ok)

    if flag:
        r4 = os.try_exec(["echo", "4a"])
    else:
        r4 = os.try_exec(["echo", "4b"])
    if r4.ok:
        print(r4.value)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))
		for _, d := range diags {
			if d.Code == lint.CodeUncheckedTry {
				t.Errorf("unexpected L002 diagnostic on valid Truth/branch checks: %v", d)
			}
		}
	})
}

func TestLinterL003_DeprecatedSymbols(t *testing.T) {
	src := `def main():
    os.system("echo hello")
    fs.read_file("test.txt")
`
	file := parseScript(t, "test.star", src)
	diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

	var deprecatedCodes []string
	for _, d := range diags {
		if d.Code == lint.CodeDeprecatedSymbol {
			deprecatedCodes = append(deprecatedCodes, d.Target)
			if d.Severity != lint.SeverityWarning {
				t.Errorf("expected SeverityWarning, got %v", d.Severity)
			}
		}
	}

	if len(deprecatedCodes) != 2 {
		t.Fatalf("expected 2 deprecation warnings, got %d: %v", len(deprecatedCodes), diags)
	}

	t.Run("fs and k8s deprecations reference real replacement symbols", func(t *testing.T) {
		src := `def main():
    fs.read_file("a.txt")
    fs.write_file("b.txt", "hi")
    k8s.control("Deployment", lambda x: None)
    k8s.debug("pod-1")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		byTarget := make(map[string]string)
		for _, d := range diags {
			if d.Code == lint.CodeDeprecatedSymbol {
				byTarget[d.Target] = d.Message
			}
		}
		want := map[string]string{
			"fs.read_file":  "fs.read_text",
			"fs.write_file": "fs.write_text",
			"k8s.control":   "k8s.controller",
			"k8s.debug":     "k8s.debug_pod",
		}
		for target, substr := range want {
			msg, ok := byTarget[target]
			if !ok {
				t.Errorf("missing L003 diagnostic for %s", target)
			} else if !strings.Contains(msg, substr) {
				t.Errorf("L003 diagnostic for %s = %q, want substring %q", target, msg, substr)
			}
		}
	})

	t.Run("strings helper deprecations suggest native methods", func(t *testing.T) {
		src := `def main():
    strings.split("a,b", ",")
    strings.trim_space("  hi  ")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		var targets []string
		for _, d := range diags {
			if d.Code == lint.CodeDeprecatedSymbol {
				targets = append(targets, d.Target)
			}
		}
		if len(targets) != 2 {
			t.Fatalf("expected 2 strings deprecation warnings, got %d: %v", len(targets), diags)
		}
	})
}

func TestLinterL004_SandboxPolicyHints(t *testing.T) {
	t.Run("subprocess exec hint", func(t *testing.T) {
		src := `def main():
    res = os.exec(["ls"])
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "--sandbox-exec-allow") {
				found = true
				if d.Severity != lint.SeverityHint {
					t.Errorf("expected SeverityHint, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected L004 sandbox exec hint, got %v", diags)
		}
	})

	t.Run("privileged port warning", func(t *testing.T) {
		src := `def main():
    srv = http.server(port=80)
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "binding port 80 requires root") {
				found = true
				if d.Severity != lint.SeverityWarning {
					t.Errorf("expected SeverityWarning, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected L004 privileged port warning, got %v", diags)
		}
	})

	t.Run("sensitive path warning", func(t *testing.T) {
		src := `def main():
    fs.write_text("/etc/shadow", "test")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "--sandbox-path-write") {
				found = true
				if d.Severity != lint.SeverityWarning {
					t.Errorf("expected SeverityWarning, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected L004 sensitive path warning, got %v", diags)
		}
	})

	t.Run("sensitive path boundary - non-boundary does not match", func(t *testing.T) {
		src := `def main():
    fs.write_text("/etcetera/myconfig.txt", "data")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "--sandbox-path-write") {
				t.Errorf("unexpected sensitive path warning for non-boundary path /etcetera: %v", d)
			}
		}
	})

	t.Run("relative path traversal detects sensitive target", func(t *testing.T) {
		src := `def main():
    fs.try_write_text("/tmp/../etc/shadow", "data")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "--sandbox-path-write") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected sensitive path warning on cleaned traversal path /tmp/../etc/shadow")
		}
	})

	t.Run("fs.path on sensitive location warns about path-read", func(t *testing.T) {
		src := `def main():
    p = fs.path("/etc/hosts")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "--sandbox-path-read") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected sensitive path warning on fs.path with --sandbox-path-read, got %v", diags)
		}
	})

	t.Run("expanded L004 coverage: shells, aliases, kwargs, http.serve, k8s.admin", func(t *testing.T) {
		src := `def handler(req):
    return "ok"

def main():
    os.shell("ls")
    os.bash("id")
    powershell("Get-Process")
    exec(["echo", "hi"])
    http.serve(handler, port=80)
    fs.write_bytes("/etc/test.bin", b"x")
    fs.read_text(path="/etc/passwd")
    fs.exists("/root/.ssh")
    fs.glob(pattern="/etc/*")
    read_bytes("/usr/lib/foo")
    write_text(path="/etc/cron.d/job", content="*")
    k8s.debug_node("node-1")
    k8s.create_token("default")
    k8s.certificate_approve("csr-1")
    k8s.certificate_deny("csr-2")
`
		file := parseScript(t, "test.star", src)
		diags := lint.Lint(file, "test.star", lint.DefaultOptions(""))

		required := []struct {
			substr string
			sev    lint.Severity
			count  int
		}{
			{"--sandbox-exec-allow", lint.SeverityHint, 4},
			{"binding port 80 requires root", lint.SeverityWarning, 1},
			{"--sandbox-path-write", lint.SeverityWarning, 2},
			{"--sandbox-path-read", lint.SeverityWarning, 4},
			{"--sandbox-call-allow=k8s.admin", lint.SeverityHint, 4},
		}
		for _, req := range required {
			matched := 0
			for _, d := range diags {
				if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, req.substr) {
					matched++
					if d.Severity != req.sev {
						t.Errorf("L004 %q severity = %v, want %v", req.substr, d.Severity, req.sev)
					}
				}
			}
			if matched != req.count {
				t.Errorf("L004 %q match count = %d, want %d (diags=%v)", req.substr, matched, req.count, diags)
			}
		}
	})
}

func TestLinterL005_LoadImports(t *testing.T) {
	tempDir := t.TempDir()

	// Create helper.star
	helperPath := filepath.Join(tempDir, "helper.star")
	if err := os.WriteFile(helperPath, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	t.Run("bare .star file error", func(t *testing.T) {
		src := `load("helper.star", "x")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad && strings.Contains(d.Message, "bare .star name") {
				found = true
				if d.Severity != lint.SeverityError {
					t.Errorf("expected SeverityError, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected bare .star L005 error, got %v", diags)
		}
	})

	t.Run("valid relative import passes", func(t *testing.T) {
		src := `load("./helper.star", "x")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad {
				t.Errorf("unexpected L005 on valid load: %v", d)
			}
		}
	})

	t.Run("missing relative import file error", func(t *testing.T) {
		src := `load("./nonexistent.star", "x")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad && strings.Contains(d.Message, "cannot resolve load target") {
				found = true
				if d.Severity != lint.SeverityError {
					t.Errorf("expected SeverityError, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected missing file L005 error, got %v", diags)
		}
	})

	t.Run("unknown non-builtin module warning", func(t *testing.T) {
		src := `load("completely_unknown_pkg", "fn")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad && strings.Contains(d.Message, "unknown module") {
				found = true
				if d.Severity != lint.SeverityWarning {
					t.Errorf("expected SeverityWarning, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected unknown module L005 warning, got %v", diags)
		}
	})

	t.Run("directory module with main.star and mod.yaml passes", func(t *testing.T) {
		modDir := filepath.Join(tempDir, "mymod")
		if err := os.MkdirAll(modDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modDir, libkite.ManifestFile), []byte("name: mymod\nversion: 0.1.0\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modDir, libkite.EntryFile), []byte("val = 42\n"), 0644); err != nil {
			t.Fatal(err)
		}

		src := `load("./mymod", "val")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad {
				t.Errorf("unexpected L005 on valid directory module: %v", d)
			}
		}
	})

	t.Run("directory module without mod.yaml fails", func(t *testing.T) {
		noManifestDir := filepath.Join(tempDir, "nomod")
		if err := os.MkdirAll(noManifestDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(noManifestDir, libkite.EntryFile), []byte("val = 42\n"), 0644); err != nil {
			t.Fatal(err)
		}

		src := `load("./nomod", "val")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad && strings.Contains(d.Message, "contains no mod.yaml") {
				found = true
				if d.Severity != lint.SeverityError {
					t.Errorf("expected SeverityError, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected directory without mod.yaml error, got %v", diags)
		}
	})

	t.Run("Windows backslash relative imports resolve cleanly", func(t *testing.T) {
		winModDir := filepath.Join(tempDir, "winmod")
		if err := os.MkdirAll(winModDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(winModDir, libkite.ManifestFile), []byte("name: winmod\nversion: 0.1.0\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(winModDir, libkite.EntryFile), []byte("val = 1\n"), 0644); err != nil {
			t.Fatal(err)
		}

		src := "load(\".\\\\helper.star\", \"x\")\nload(\".\\\\winmod\", \"val\")\n"
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad {
				t.Errorf("unexpected L005 on Windows backslash relative load: %v", d)
			}
		}
	})

	t.Run("directory module without main.star fails", func(t *testing.T) {
		emptyDir := filepath.Join(tempDir, "emptymod")
		if err := os.MkdirAll(emptyDir, 0755); err != nil {
			t.Fatal(err)
		}

		src := `load("./emptymod", "val")`
		file := parseScript(t, filepath.Join(tempDir, "script.star"), src)
		diags := lint.Lint(file, filepath.Join(tempDir, "script.star"), lint.DefaultOptions(tempDir))

		found := false
		for _, d := range diags {
			if d.Code == lint.CodeUnresolvedLoad && strings.Contains(d.Message, "contains no main.star") {
				found = true
				if d.Severity != lint.SeverityError {
					t.Errorf("expected SeverityError, got %v", d.Severity)
				}
			}
		}
		if !found {
			t.Errorf("expected directory without main.star error, got %v", diags)
		}
	})
}

func TestSinglePassWalkCoversDefParamsAndSensitivePaths(t *testing.T) {
	src := `
def helper(a=os.exec("id"), p=fs.path("/etc/passwd")):
    r = fs.try_read("data.txt")
    return r

helper()
r = fs.try_read("other.txt")
if r.ok:
    pass
`
	file := parseScript(t, "params.star", src)
	diags := lint.Lint(file, "params.star", lint.DefaultOptions(""))

	var sawExec, sawPath, sawUnchecked bool
	for _, d := range diags {
		if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "os.exec") {
			sawExec = true
		}
		if d.Code == lint.CodeSandboxPolicy && strings.Contains(d.Message, "/etc/passwd") {
			sawPath = true
		}
		if d.Code == lint.CodeUncheckedTry {
			sawUnchecked = true
		}
	}
	if !sawExec || !sawPath || !sawUnchecked {
		t.Fatalf("expected L004 (os.exec, /etc/passwd) from def params and L002 inside helper scope; got diags=%v", diags)
	}

	sensitive := []string{"/etc", "/etc/passwd", "/var/../../etc/shadow", `C:\Windows\System32`, "c:/windows/win.ini", `C:\Program Files (x86)\tool`}
	for _, p := range sensitive {
		if !lint.IsSensitivePath(p) {
			t.Errorf("IsSensitivePath(%q) = false, want true", p)
		}
	}
	safe := []string{"/etcetera/file", "./etc/config", `C:\Users\alice\work`}
	for _, p := range safe {
		if lint.IsSensitivePath(p) {
			t.Errorf("IsSensitivePath(%q) = true, want false", p)
		}
	}
}

func TestKnownModulesParityWithRegistry(t *testing.T) {
	opts := lint.DefaultOptions("")
	reg := loader.NewDefaultRegistry(nil)

	want := make(map[string]bool)
	for _, name := range reg.Names() {
		want[string(name)] = true
	}
	want["k8s"] = true
	want["mcp"] = true

	if len(opts.KnownModules) != len(want) {
		t.Fatalf("KnownModules count = %d, want %d (got=%v, want=%v)", len(opts.KnownModules), len(want), opts.KnownModules, want)
	}
	for mod := range want {
		if !opts.KnownModules[mod] {
			t.Errorf("KnownModules missing real built-in module %q", mod)
		}
	}
	for _, stale := range []string{"ai", "crypto", "env", "math", "semver"} {
		if opts.KnownModules[stale] {
			t.Errorf("KnownModules unexpectedly contains non-existent module %q", stale)
		}
	}
	if !opts.KnownModules["sandbox"] {
		t.Error("KnownModules missing sandbox module")
	}
}
