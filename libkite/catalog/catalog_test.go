package catalog_test

import (
	"slices"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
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
		{"ssh.config", "ssh.client"},
		{"zip.file", "zip.archive"},
		{"containers.config", "containers.client"},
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

type testSubNSModule struct{}

func (m *testSubNSModule) Name() libkite.ModuleName { return "demo" }
func (m *testSubNSModule) Description() string      { return "demo module" }
func (m *testSubNSModule) Aliases() starlark.StringDict {
	return nil
}
func (m *testSubNSModule) FactoryMethod() string { return "" }
func (m *testSubNSModule) Load(_ *libkite.ModuleConfig) (starlark.StringDict, error) {
	sub := &starlarkstruct.Module{
		Name: "demo.sub",
		Members: starlark.StringDict{
			"item": starlark.NewBuiltin("demo.sub.item", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				return starlark.None, nil
			}),
		},
	}
	mod := libkite.NewTryModule("demo", starlark.StringDict{
		"VER": starlark.String("1.0"),
		"sub": sub,
		"fn": starlark.NewBuiltin("demo.fn", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			return starlark.None, nil
		}),
	})
	return starlark.StringDict{"demo": mod}, nil
}

func TestCatalog_KindClassificationAndSubNamespaces(t *testing.T) {
	reg := libkite.NewRegistry(nil)
	reg.Register(&testSubNSModule{})
	cat := catalog.Build(reg)

	demoMembers := symbolMap(cat.Members("demo"))
	if demoMembers["VER"].Kind != catalog.KindConstant {
		t.Errorf("demo.VER kind = %v, want KindConstant", demoMembers["VER"].Kind)
	}
	if demoMembers["sub"].Kind != catalog.KindNamespace {
		t.Errorf("demo.sub kind = %v, want KindNamespace", demoMembers["sub"].Kind)
	}
	if demoMembers["fn"].Kind != catalog.KindFunction {
		t.Errorf("demo.fn kind = %v, want KindFunction", demoMembers["fn"].Kind)
	}
	subMembers := symbolMap(cat.Members("demo.sub"))
	if subMembers["item"].Kind != catalog.KindFunction {
		t.Errorf("demo.sub.item kind = %v, want KindFunction", subMembers["item"].Kind)
	}
	if ret, ok := cat.FactoryReturns("demo.sub"); !ok || ret != "demo.sub" {
		t.Errorf("FactoryReturns(demo.sub) = (%q, %v), want demo.sub", ret, ok)
	}

	// Nonexistent try_ on known module/member must not synthesize docs from stale fallback.
	if _, ok := cat.LookupMember("demo", "try_VER"); ok {
		t.Error("expected LookupMember(demo, try_VER) to return false")
	}

	// Direct DocIndex skips try_ synthesis on properties and isolates module vs object lookups.
	idx := catalog.NewDocIndex([]apidocs.Entry{
		{Module: "fs", Receiver: "fs", Name: "read_text", Signature: "fs.read_text(path)", Doc: "Module read"},
		{Module: "fs", Receiver: "p", Name: "parent", Signature: "p.parent", Doc: "Parent dir", IsProperty: true},
	})
	if _, ok := idx.LookupMember("fs", "parent"); ok {
		t.Error("module owner fs must not match object member parent")
	}
	if _, ok := idx.LookupMember("fs.path", "try_parent"); ok {
		t.Error("property member must not synthesize try_ variant")
	}

	// Known runtime owner fs must not match fs.try_nonexistent or bogus fs.parent.
	fullCat := buildCatalog(t)
	pathMembers := symbolMap(fullCat.Members("fs.path"))
	if pathMembers["parent"].Kind != catalog.KindProperty {
		t.Errorf("fs.path.parent kind = %v, want KindProperty", pathMembers["parent"].Kind)
	}
	if _, ok := fullCat.LookupMember("fs", "try_nonexistent"); ok {
		t.Error("known owner fs should not resolve nonexistent try_ member")
	}
	timeMembers := symbolMap(fullCat.Members("time"))
	if timeMembers["RFC3339"].Kind != catalog.KindConstant {
		t.Errorf("time.RFC3339 kind = %v, want KindConstant", timeMembers["RFC3339"].Kind)
	}
}

func TestCatalog_TypedModulesMatchRuntimeAttrNames(t *testing.T) {
	reg := loader.NewDefaultRegistry(nil)
	cat := catalog.Build(reg)

	exported := make(map[string]bool)
	for _, name := range reg.Names() {
		mod, ok := reg.Get(name)
		if !ok {
			continue
		}
		tm, ok := mod.(libkite.TypedModule)
		if !ok {
			continue
		}
		prefix := string(mod.Name()) + "."
		for _, et := range tm.ExportedTypes() {
			if !strings.HasPrefix(et.Name, prefix) {
				t.Errorf("module %q exported type %q missing %q prefix", mod.Name(), et.Name, prefix)
			}
			exported[et.Name] = true
		}
	}

	for _, name := range reg.Names() {
		mod, ok := reg.Get(name)
		if !ok {
			continue
		}
		tm, ok := mod.(libkite.TypedModule)
		if !ok {
			continue
		}
		for _, et := range tm.ExportedTypes() {
			if et.Value == nil {
				continue
			}
			attrNames := et.Value.AttrNames()
			if !slices.IsSorted(attrNames) {
				t.Errorf("%s AttrNames() is not sorted: %v", et.Name, attrNames)
			}
			syms := cat.Members(et.Name)
			symByName := symbolMap(syms)
			for _, attr := range attrNames {
				if _, ok := symByName[attr]; !ok {
					t.Errorf("catalog missing member %q on exported type %q", attr, et.Name)
				}
			}
			if len(symByName) != len(attrNames) {
				t.Errorf("catalog member count for %q = %d, want %d (%v)", et.Name, len(symByName), len(attrNames), attrNames)
			}
			for retMethod, retTarget := range et.Returns {
				if !slices.Contains(attrNames, retMethod) {
					t.Errorf("%s Returns method %q not found in AttrNames()", et.Name, retMethod)
				}
				if !exported[retTarget] {
					t.Errorf("%s Returns[%q] = %q is not an exported type", et.Name, retMethod, retTarget)
				}
			}
		}
	}

	for callee, targetType := range cat.FactoryReturnMappings() {
		root, _, _ := strings.Cut(callee, ".")
		if !cat.IsModule(root) {
			continue
		}
		lastDot := strings.LastIndex(callee, ".")
		if lastDot <= 0 {
			t.Errorf("factory callee %q missing owner dot", callee)
			continue
		}
		owner, member := callee[:lastDot], callee[lastDot+1:]
		if _, ok := cat.LookupMember(owner, member); !ok {
			t.Errorf("factory callee %q does not resolve to existing symbol (%s, %s)", callee, owner, member)
		}
		if !exported[targetType] {
			t.Errorf("factory target %q -> %q is not an exported type", callee, targetType)
		}
		if targetType != "sql.stmt" && len(cat.Members(targetType)) == 0 {
			t.Errorf("factory target type %q for %q has zero catalog members", targetType, callee)
		}
	}
}
