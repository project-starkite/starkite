package lsp

import (
	"bytes"
	"testing"

	"github.com/project-starkite/starkite/libkite/lint"
)

func TestScannerEdgeCases(t *testing.T) {
	t.Run("calleeOf", func(t *testing.T) {
		cases := []struct {
			expr   string
			want   string
			wantOK bool
		}{
			{`http.url("https://host/a(b)")`, `http.url`, true},
			{`http.url("https://host/a(b)").get()`, `http.url("https://host/a(b)").get`, true},
			{`os.exec("echo \"hi)\"")`, `os.exec`, true},
			{`func("""hello ) world""")`, `func`, true},
			{`fs.path(r"C:\dir\")`, `fs.path`, true},
			{`("a.b")`, ``, false},
			{`foo(a) + bar`, ``, false},
			{`foo((bar)`, ``, false},
			{`foo[0]`, ``, false},
		}
		for _, tc := range cases {
			got, ok := calleeOf(tc.expr)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("calleeOf(%q) = (%q, %v), want (%q, %v)", tc.expr, got, ok, tc.want, tc.wantOK)
			}
		}
	})

	t.Run("splitLast", func(t *testing.T) {
		cases := []struct {
			expr       string
			wantOwner  string
			wantMember string
			wantOK     bool
		}{
			{`fs.path`, `fs`, `path`, true},
			{`fs.path("dir/a.txt").parent`, `fs.path("dir/a.txt")`, `parent`, true},
			{`http.url("https://host/a.b").get`, `http.url("https://host/a.b")`, `get`, true},
			{`a(b.c).d`, `a(b.c)`, `d`, true},
			{`fs.path(r"C:\dir\").name`, `fs.path(r"C:\dir\")`, `name`, true},
			{`"a.b"`, ``, ``, false},
			{`(foo.bar)`, ``, ``, false},
			{`foo("a.b`, ``, ``, false},
			{`foo.bar[0]`, ``, ``, false},
			{`foo.`, ``, ``, false},
			{`.bar`, ``, ``, false},
		}
		for _, tc := range cases {
			owner, member, ok := splitLast(tc.expr)
			if ok != tc.wantOK || owner != tc.wantOwner || member != tc.wantMember {
				t.Errorf("splitLast(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.expr, owner, member, ok, tc.wantOwner, tc.wantMember, tc.wantOK)
			}
		}
	})
}

// FuzzCalleeOfAndSplitLast verifies quote-, escape-, and bracket-aware scanning
// and UTF-16 diagnostic conversion across arbitrary inputs without panicking.
func FuzzCalleeOfAndSplitLast(f *testing.F) {
	f.Add(`http.url("https://host/a(b)").get()`, uint16(1), uint16(8))
	f.Add(`fs.path("dir/a.txt").parent.join("sub")`, uint16(1), uint16(12))
	f.Add(`msg = "🚀"; os.exec("a\"b)")`, uint16(1), uint16(15))
	f.Add(`func('''a)b''')`, uint16(2), uint16(3))
	f.Add(`r"C:\temp\".strip()`, uint16(1), uint16(25))

	f.Fuzz(func(t *testing.T, expr string, line, col uint16) {
		if len(expr) > 4<<10 {
			return
		}
		if callee, ok := calleeOf(expr); ok {
			if callee == "" {
				t.Fatalf("calleeOf(%q) returned empty callee with ok=true", expr)
			}
		}
		if owner, member, ok := splitLast(expr); ok {
			if owner == "" || !isSimpleIdent(member) {
				t.Fatalf("splitLast(%q) = (%q, %q, true) violated invariants", expr, owner, member)
			}
		}
		lines := bytes.Split([]byte(expr), []byte("\n"))
		pos := runePosToLSP(lines, lint.Position{Line: int(line), Column: int(col)})
		if pos.Line < 0 || pos.Character < 0 {
			t.Fatalf("runePosToLSP returned negative position %+v", pos)
		}
	})
}
