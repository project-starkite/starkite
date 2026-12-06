package catalog_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/project-starkite/starkite/libkite/catalog"
	"github.com/project-starkite/starkite/libkite/catalog/apidocs"
	"github.com/project-starkite/starkite/libkite/loader"
)

func buildCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	reg := loader.NewDefaultRegistry(nil)
	return catalog.Build(reg)
}

func symbolMap(symbols []catalog.Symbol) map[string]catalog.Symbol {
	out := make(map[string]catalog.Symbol, len(symbols))
	for _, s := range symbols {
		out[s.Name] = s
	}
	return out
}

func TestCatalog_Globals(t *testing.T) {
	cat := buildCatalog(t)
	globals := symbolMap(cat.Globals())

	// Test module namespaces
	for _, want := range []string{"fs", "http", "os", "json", "yaml", "csv", "sql", "ssh"} {
		sym, ok := globals[want]
		if !ok {
			t.Errorf("module namespace %q missing from globals", want)
		} else if sym.Kind != catalog.KindNamespace {
			t.Errorf("module %q has kind %v, want KindNamespace", want, sym.Kind)
		}
	}

	// Test global aliases
	for _, want := range []string{"printf", "read_text", "path", "var_str"} {
		if _, ok := globals[want]; !ok {
			t.Errorf("global alias %q missing from globals", want)
		}
	}

	// Test runtime predeclared builtins
	for _, want := range []string{"struct", "Result", "defer", "on_signal", "fail", "exit"} {
		sym, ok := globals[want]
		if !ok {
			t.Errorf("runtime builtin %q missing from globals", want)
		} else if sym.Kind != catalog.KindFunction {
			t.Errorf("runtime builtin %q has kind %v, want KindFunction", want, sym.Kind)
		}
	}
	if sym := globals["struct"]; sym.Signature == "" || sym.Doc == "" {
		t.Errorf("struct global missing docs: signature=%q doc=%q", sym.Signature, sym.Doc)
	}

	// Verify sorting
	all := cat.Globals()
	for i := 1; i < len(all); i++ {
		if all[i-1].Name > all[i].Name {
			t.Errorf("globals not sorted: %q > %q", all[i-1].Name, all[i].Name)
		}
	}
}

func TestCatalog_ModuleMembersAndTryVariants(t *testing.T) {
	cat := buildCatalog(t)
	fsMembers := symbolMap(cat.Members("fs"))

	for _, want := range []string{"path", "try_path", "read_text", "try_read_text"} {
		if _, ok := fsMembers[want]; !ok {
			t.Errorf("fs member %q missing", want)
		}
	}

	if sym, ok := fsMembers["try_path"]; ok {
		if sym.SortText == "" || sym.SortText[0] != '9' {
			t.Errorf("try_path sortText = %q, want prefix '9'", sym.SortText)
		}
	}

	// Test os module: must have exec and try_exec, and absolutely no try_try_exec
	osMembers := symbolMap(cat.Members("os"))
	if _, ok := osMembers["exec"]; !ok {
		t.Errorf("os.exec missing")
	}
	if _, ok := osMembers["try_exec"]; !ok {
		t.Errorf("os.try_exec missing")
	}
	for name := range osMembers {
		if strings.HasPrefix(name, "try_try_") {
			t.Errorf("found unwanted %q in os members", name)
		}
	}
}

func TestCatalog_DeclarativeTypes(t *testing.T) {
	cat := buildCatalog(t)

	// fs.path object members
	pathMembers := symbolMap(cat.Members("fs.path"))
	for _, want := range []string{"read_text", "write_text", "exists", "parent", "try_read_text"} {
		if _, ok := pathMembers[want]; !ok {
			t.Errorf("fs.path missing member %q", want)
		}
	}

	// http.url object members
	urlMembers := symbolMap(cat.Members("http.url"))
	for _, want := range []string{"get", "post", "try_get", "try_post"} {
		if _, ok := urlMembers[want]; !ok {
			t.Errorf("http.url missing member %q", want)
		}
	}

	// sql.connection object members
	sqlConnMembers := symbolMap(cat.Members("sql.connection"))
	for _, want := range []string{"begin", "query", "exec", "try_begin"} {
		if _, ok := sqlConnMembers[want]; !ok {
			t.Errorf("sql.connection missing member %q", want)
		}
	}
}

func TestCatalog_FactoryReturns(t *testing.T) {
	cat := buildCatalog(t)

	tests := []struct {
		callee string
		want   string
	}{
		{"fs.path", "fs.path"},
		{"http.url", "http.url"},
		{"http.get", "http.response"},
		{"http.url.get", "http.response"},
		{"sql.open", "sql.connection"},
		{"sql.connection.begin", "sql.transaction"},
		{"json.file", "json.file"},
		{"ssh.client", "ssh.client"},
		{"k8s.config", "k8s.client"},
		{"k8s.controller", "k8s.controller"},
		{"k8s.webhook", "k8s.webhook"},
		{"k8s.finalizer", "k8s.finalizer"},
		{"k8s.condition", "k8s.condition"},
		{"k8s.client.controller", "k8s.controller"},
		{"k8s.client.finalizer", "k8s.finalizer"},
		{"k8s.client.condition", "k8s.condition"},
	}

	for _, tt := range tests {
		got, ok := cat.FactoryReturns(tt.callee)
		if !ok || got != tt.want {
			t.Errorf("FactoryReturns(%q) = (%q, %v), want (%q, true)", tt.callee, got, ok, tt.want)
		}
	}
}

func TestCatalog_DocumentationAttached(t *testing.T) {
	cat := buildCatalog(t)

	fsMembers := symbolMap(cat.Members("fs"))
	pathSym, ok := fsMembers["path"]
	if !ok {
		t.Fatal("fs.path member not found")
	}
	if pathSym.Signature == "" {
		t.Error("fs.path has no signature attached")
	}
	if pathSym.Doc == "" {
		t.Error("fs.path has no documentation prose attached")
	}

	// Try variant inherits doc
	tryPathSym, ok := fsMembers["try_path"]
	if !ok {
		t.Fatal("fs.try_path member not found")
	}
	if !strings.Contains(tryPathSym.Doc, "Result") {
		t.Errorf("fs.try_path doc missing Result mention: %q", tryPathSym.Doc)
	}
}

func TestCatalog_IndexedLookupsAndOwners(t *testing.T) {
	cat := buildCatalog(t)

	if sym, ok := cat.LookupGlobal("fs"); !ok || sym.Kind != catalog.KindNamespace {
		t.Fatalf("LookupGlobal(fs) = (%+v, %v), want KindNamespace", sym, ok)
	}
	if _, ok := cat.LookupGlobal("definitely_missing_global"); ok {
		t.Fatal("expected LookupGlobal miss for unknown name")
	}

	if sym, ok := cat.LookupMember("fs", "path"); !ok || sym.Signature == "" {
		t.Fatalf("LookupMember(fs, path) = (%+v, %v), want documented symbol", sym, ok)
	}
	if _, ok := cat.LookupMember("fs", "nonexistent_member"); ok {
		t.Fatal("expected LookupMember miss for unknown fs member")
	}

	// Doc index fallback still resolves members from editions not registered here.
	if sym, ok := cat.LookupMember("k8s", "apply"); !ok || sym.Doc == "" {
		t.Fatalf("LookupMember(k8s, apply) fallback failed: (%+v, %v)", sym, ok)
	}

	owners := cat.Owners()
	if len(owners) == 0 {
		t.Fatal("Owners() returned empty slice")
	}

	sqlTypes := cat.TypesForModule("sql")
	for _, want := range []string{"sql.connection", "sql.transaction"} {
		if !slices.Contains(sqlTypes, want) {
			t.Errorf("TypesForModule(sql) = %v, missing %q", sqlTypes, want)
		}
	}
}

func TestDocIndex_DottedReceiversDoNotCollide(t *testing.T) {
	idx := catalog.NewDocIndex([]apidocs.Entry{
		{Module: "k8s", Receiver: "k8s", Name: "get", Signature: "k8s.get(kind)", Doc: "Get object"},
		{Module: "k8s", Receiver: "k8s.condition", Name: "get", Signature: "k8s.condition.get(obj, type)", Doc: "Get condition"},
		{Module: "k8s", Receiver: "k8s.controller", Name: "start", Signature: "ctrl.start()", Doc: "Start controller"},
		{Module: "k8s", Receiver: "k8s.webhook", Name: "start", Signature: "wh.start()", Doc: "Start webhook"},
	})

	if e, ok := idx.LookupMember("k8s", "get"); !ok || e.Doc != "Get object" {
		t.Fatalf("k8s.get = (%+v, %v)", e, ok)
	}
	if e, ok := idx.LookupMember("k8s.condition", "get"); !ok || e.Doc != "Get condition" {
		t.Fatalf("k8s.condition.get = (%+v, %v)", e, ok)
	}
	if e, ok := idx.LookupMember("k8s.client", "get"); !ok || e.Doc != "Get object" {
		t.Fatalf("k8s.client.get module fallback = (%+v, %v)", e, ok)
	}
	if e, ok := idx.LookupMember("k8s.controller", "start"); !ok || e.Doc != "Start controller" {
		t.Fatalf("k8s.controller.start = (%+v, %v)", e, ok)
	}
	if e, ok := idx.LookupMember("k8s.webhook", "start"); !ok || e.Doc != "Start webhook" {
		t.Fatalf("k8s.webhook.start = (%+v, %v)", e, ok)
	}
	if e, ok := idx.LookupMember("k8s.webhook", "try_start"); !ok || !strings.Contains(e.Doc, "Start webhook") || e.Returns != "Result" {
		t.Fatalf("k8s.webhook.try_start = (%+v, %v)", e, ok)
	}
}
