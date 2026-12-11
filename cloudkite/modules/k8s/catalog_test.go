package k8s

import (
	"slices"
	"testing"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/catalog"
)

func TestK8sCatalogParity(t *testing.T) {
	reg := libkite.NewRegistry(nil)
	mod := New()
	reg.Register(mod)

	cat := catalog.Build(reg)

	wantTypes := []string{
		"k8s.client",
		"k8s.controller",
		"k8s.webhook",
		"k8s.finalizer",
		"k8s.condition",
		"k8s.port_forward",
	}
	gotTypes := cat.TypesForModule("k8s")
	for _, want := range wantTypes {
		if !slices.Contains(gotTypes, want) {
			t.Errorf("TypesForModule(k8s) = %v, missing %q", gotTypes, want)
		}
	}

	for _, td := range mod.ExportedTypes() {
		if td.Value == nil {
			t.Errorf("ExportedTypes entry %q has nil Value", td.Name)
			continue
		}
		names := td.Value.AttrNames()
		if !slices.IsSorted(names) {
			t.Errorf("%s.AttrNames() is not sorted: %v", td.Name, names)
		}
		// Verify Attr(name) is safe on zero-value prototypes for non-callables/builtins.
		if _, err := td.Value.Attr(names[0]); err != nil {
			t.Errorf("%s.Attr(%q) error on zero value: %v", td.Name, names[0], err)
		}
	}

	objMembers := cat.Members("k8s.obj")
	if len(objMembers) == 0 {
		t.Fatal("Members(k8s.obj) is empty")
	}
	objByName := make(map[string]catalog.Symbol, len(objMembers))
	for _, sym := range objMembers {
		objByName[sym.Name] = sym
	}
	for _, wantObj := range []string{"deployment", "pod", "security_context", "reference_grant", "crd", "container"} {
		sym, ok := objByName[wantObj]
		if !ok {
			t.Errorf("k8s.obj missing %q", wantObj)
			continue
		}
		if sym.Doc == "" {
			t.Errorf("k8s.obj.%s has empty Doc", wantObj)
		}
	}

	subMemberChecks := []struct {
		owner string
		name  string
		kind  catalog.Kind
	}{
		{"k8s.finalizer", "has", catalog.KindFunction},
		{"k8s.finalizer", "add", catalog.KindFunction},
		{"k8s.finalizer", "remove", catalog.KindFunction},
		{"k8s.condition", "get", catalog.KindFunction},
		{"k8s.condition", "set", catalog.KindFunction},
		{"k8s.port_forward", "local_port", catalog.KindProperty},
		{"k8s.port_forward", "stop", catalog.KindFunction},
	}
	for _, tc := range subMemberChecks {
		sym, ok := cat.LookupMember(tc.owner, tc.name)
		if !ok {
			t.Errorf("LookupMember(%q, %q) = false", tc.owner, tc.name)
			continue
		}
		if sym.Kind != tc.kind {
			t.Errorf("%s.%s Kind = %v, want %v", tc.owner, tc.name, sym.Kind, tc.kind)
		}
		if sym.Doc == "" {
			t.Errorf("%s.%s has empty Doc", tc.owner, tc.name)
		}
	}

	if sym, ok := cat.LookupMember("k8s", "logs_follow"); !ok || sym.Returns != "int" {
		t.Errorf("k8s.logs_follow = (%+v, %v), want Returns=\"int\"", sym, ok)
	}
	if sym, ok := cat.LookupMember("k8s", "version"); !ok || len(sym.Params) != 0 {
		t.Errorf("k8s.version = (%+v, %v), want empty Params", sym, ok)
	}
	if sym, ok := cat.LookupMember("k8s", "api_resources"); !ok || len(sym.Params) != 0 {
		t.Errorf("k8s.api_resources = (%+v, %v), want empty Params", sym, ok)
	}
	if sym, ok := cat.LookupMember("k8s", "event"); !ok || slices.Contains(sym.Params, "timeout") {
		t.Errorf("k8s.event = (%+v, %v), should not contain param 'timeout'", sym, ok)
	}
	if sym, ok := cat.LookupMember("k8s", "apply"); !ok || !slices.Contains(sym.Params, "owner") {
		t.Errorf("k8s.apply = (%+v, %v), want param 'owner'", sym, ok)
	}
	for _, fn := range []string{"patch", "cordon", "uncordon", "taint", "untaint"} {
		if sym, ok := cat.LookupMember("k8s", fn); !ok || !slices.Contains(sym.Params, "dry_run") {
			t.Errorf("k8s.%s = (%+v, %v), want param 'dry_run'", fn, sym, ok)
		}
	}

	fleetSym, ok := cat.LookupMember("k8s.client", "fleet")
	if !ok {
		t.Fatal("LookupMember(k8s.client, fleet) = false")
	}
	for _, param := range []string{"kind", "namespace", "labels", "label_selector", "fields", "timeout"} {
		if !slices.Contains(fleetSym.Params, param) {
			t.Errorf("k8s.client.fleet Params = %v, missing %q", fleetSym.Params, param)
		}
	}

	returns := cat.FactoryReturnMappings()
	wantReturns := map[string]string{
		"k8s.config":              "k8s.client",
		"k8s.port_forward":        "k8s.port_forward",
		"k8s.client.port_forward": "k8s.port_forward",
		"k8s.client.fleet":        "fleet.fleet",
	}
	for callee, want := range wantReturns {
		if got := returns[callee]; got != want {
			t.Errorf("FactoryReturnMappings()[%q] = %q, want %q", callee, got, want)
		}
	}
}
