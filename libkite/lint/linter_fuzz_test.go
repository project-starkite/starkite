package lint

import (
	"os"
	"path/filepath"
	"testing"

	"go.starlark.net/syntax"
)

// FuzzLint verifies that the dialect linter handles arbitrary valid and edge-case
// Starlark syntax trees deterministically without panicking.
func FuzzLint(f *testing.F) {
	f.Add([]byte("def main():\n    print('hello')\nmain()\n"))
	f.Add([]byte("res = os.try_exec('echo', ['hi'])\nprint(res.value)\n"))
	f.Add([]byte("load('helper.star', 'h')\nh.run()\n"))
	f.Add([]byte("http.server(port=80)\nfs.path('/etc/shadow').read_text()\nstrings.split('a,b', ',')\n"))
	f.Add([]byte("http.serve(lambda r: r, port=80)\nfs.write_text(path='/etc/hosts', content='x')\n"))
	f.Add([]byte("r = os.try_exec('id')\nif not r:\n    fail(r.err)\nr = fs.try_read_text('x')\n"))
	f.Add([]byte("bash('ls')\nk8s.debug_node('node-1')\nload('.\\\\sub\\\\mod', 'x')\n"))
	f.Add([]byte("def f(x=os.try_exec('ls')):\n    return x\n"))

	callerDir := filepath.Join(os.TempDir(), "starkite-lint-fuzz-nonexistent")
	opts := DefaultOptions(callerDir)
	parseOpts := syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true}

	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 32<<10 {
			return
		}
		file, err := parseOpts.Parse("fuzz.star", src, 0)
		if err != nil {
			return
		}

		diags1 := Lint(file, "fuzz.star", opts)
		diags2 := Lint(file, "fuzz.star", opts)
		if len(diags1) != len(diags2) {
			t.Fatalf("non-deterministic diagnostic count: %d vs %d", len(diags1), len(diags2))
		}
		for i, d := range diags1 {
			if d.Code != diags2[i].Code {
				t.Fatalf("non-deterministic diagnostic[%d] code: %s vs %s", i, d.Code, diags2[i].Code)
			}
			if d.Code == "" || d.Message == "" {
				t.Fatalf("diagnostic[%d] missing Code or Message: %+v", i, d)
			}
			if d.Range.Start.Line < 0 || d.Range.Start.Column < 0 {
				t.Fatalf("diagnostic[%d] has negative source range: %+v", i, d.Range)
			}
		}
	})
}
