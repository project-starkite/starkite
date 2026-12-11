package apidocs

import (
	"slices"
	"strings"
	"testing"
)

func TestParseFile_SkipsProseAndFencedTables(t *testing.T) {
	md := `
# Sample

| Category | Functions |
|---|---|
| [CRUD](#crud) | ` + "`get`" + `, ` + "`list`" + ` |

| Function | Returns | Description |
|---|---|---|
| ` + "`demo.run(cmd, sep=\",\", flags=[\"a\",\"b\"], filter=\"x=1,y=2\")`" + ` | ` + "`dict` \\| `None`" + ` | Execute with ` + "`a | b`" + ` or ` + "`x \\| y`" + ` |

| Parameter | Type | Default | Description |
|---|---|---|---|
| ` + "`cmd`" + ` | ` + "`string`" + ` | ` + "`\"\"`" + ` | Command name |

` + "```text\n| Name | Role |\n|---|---|\n| frontend | web |\n```" + `
`
	entries, err := parseFile("demo", strings.NewReader(md))
	if err != nil {
		t.Fatalf("parseFile: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Name != "run" || e.Receiver != "demo" {
		t.Fatalf("unexpected entry identity: %+v", e)
	}
	wantParams := []string{"cmd", "sep", "flags", "filter"}
	if !slices.Equal(e.Params, wantParams) {
		t.Fatalf("Params = %v, want %v", e.Params, wantParams)
	}
	if e.Returns != "dict or None" {
		t.Fatalf("Returns = %q, want %q", e.Returns, "dict or None")
	}
	if !strings.Contains(e.Doc, "a | b") || !strings.Contains(e.Doc, "x | y") {
		t.Fatalf("Doc lost piped code/escape: %q", e.Doc)
	}
}
