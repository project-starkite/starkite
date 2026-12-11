package mcp

import (
	"slices"
	"testing"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/catalog"
)

func TestMCPCatalogParity(t *testing.T) {
	reg := libkite.NewRegistry(nil)
	mod := New()
	reg.Register(mod)

	cat := catalog.Build(reg)

	wantTypes := []string{"mcp.client", "mcp.tools", "mcp.client_tool", "mcp.result"}
	gotTypes := cat.TypesForModule("mcp")
	for _, want := range wantTypes {
		if !slices.Contains(gotTypes, want) {
			t.Errorf("TypesForModule(mcp) = %v, missing %q", gotTypes, want)
		}
	}

	// Verify AttrNames ordering and zero-value nil safety on all exported prototypes.
	for _, td := range mod.ExportedTypes() {
		if td.Value == nil {
			t.Errorf("ExportedTypes entry %q has nil Value", td.Name)
			continue
		}
		names := td.Value.AttrNames()
		if !slices.IsSorted(names) {
			t.Errorf("%s.AttrNames() = %v, want sorted", td.Name, names)
		}
		for _, attr := range names {
			v, err := td.Value.Attr(attr)
			if err != nil {
				t.Errorf("%s.Attr(%q) returned error on zero value: %v", td.Name, attr, err)
			}
			if v == nil {
				t.Errorf("%s.Attr(%q) returned nil on zero value", td.Name, attr)
			}
		}
	}

	if nsNames := (&MCPToolsNamespace{}).AttrNames(); len(nsNames) != 0 {
		t.Errorf("zero (&MCPToolsNamespace{}).AttrNames() = %v, want empty", nsNames)
	}
	if v, err := (&MCPClient{}).Attr("tools"); err != nil || v == nil {
		t.Errorf("(&MCPClient{}).Attr(\"tools\") = (%v, %v), want non-nil namespace", v, err)
	}
	if v, err := (&MCPResult{}).Attr("content"); err != nil || v == nil {
		t.Errorf("(&MCPResult{}).Attr(\"content\") = (%v, %v), want non-nil list", v, err)
	}

	if got := (&MCPTool{}).Type(); got != "mcp.ClientTool" {
		t.Errorf("(&MCPTool{}).Type() = %q, want %q", got, "mcp.ClientTool")
	}
	if got := (&Tool{}).Type(); got != "mcp.Tool" {
		t.Errorf("(&Tool{}).Type() = %q, want %q", got, "mcp.Tool")
	}

	memberChecks := []struct {
		owner string
		name  string
		kind  catalog.Kind
	}{
		{"mcp", "serve", catalog.KindFunction},
		{"mcp", "connect", catalog.KindFunction},
		{"mcp.client", "tools", catalog.KindProperty},
		{"mcp.client", "call", catalog.KindFunction},
		{"mcp.client", "close", catalog.KindFunction},
		{"mcp.client_tool", "name", catalog.KindProperty},
		{"mcp.client_tool", "description", catalog.KindProperty},
		{"mcp.result", "text", catalog.KindProperty},
		{"mcp.result", "content", catalog.KindProperty},
		{"mcp.result", "is_error", catalog.KindProperty},
	}

	for _, tc := range memberChecks {
		sym, ok := cat.LookupMember(tc.owner, tc.name)
		if !ok {
			t.Errorf("LookupMember(%q, %q) = false, want true", tc.owner, tc.name)
			continue
		}
		if sym.Kind != tc.kind {
			t.Errorf("%s.%s Kind = %v, want %v", tc.owner, tc.name, sym.Kind, tc.kind)
		}
		if sym.Doc == "" {
			t.Errorf("%s.%s has empty Doc", tc.owner, tc.name)
		}
	}

	returns := cat.FactoryReturnMappings()
	wantReturns := map[string]string{
		"mcp.connect":      "mcp.client",
		"mcp.client.tools": "mcp.tools",
		"mcp.client.call":  "mcp.result",
	}
	for callee, want := range wantReturns {
		if got := returns[callee]; got != want {
			t.Errorf("FactoryReturnMappings()[%q] = %q, want %q", callee, got, want)
		}
	}
}
