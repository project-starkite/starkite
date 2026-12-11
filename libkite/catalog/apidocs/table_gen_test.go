package apidocs

import (
	"slices"
	"strings"
	"testing"
)

func TestDocTableIntegrity(t *testing.T) {
	if len(Table) < 500 {
		t.Fatalf("expected at least 500 API doc table entries, got %d", len(Table))
	}

	modules := make(map[string]int)
	disallowedNames := []string{"Category", "Operation", "Preset", "Arg shape", "Driver", "Profile", "Parameter", "Field", "Kwarg"}
	for _, entry := range Table {
		if entry.Module == "" {
			t.Errorf("entry has empty module: %+v", entry)
		}
		if entry.Name == "" {
			t.Errorf("entry has empty name: %+v", entry)
		}
		if entry.Signature == "" {
			t.Errorf("entry has empty signature: %+v", entry)
		}
		if strings.HasPrefix(entry.Name, "[") {
			t.Errorf("non-API markdown link entry leaked into Table: %+v", entry)
		}
		if slices.Contains(disallowedNames, entry.Name) {
			t.Errorf("non-API table header/row %q leaked into Table: %+v", entry.Name, entry)
		}
		if entry.Module == "table" && entry.Receiver == "" && (entry.Name == "frontend" || entry.Name == "backend" || entry.Name == "worker") {
			t.Errorf("fenced ASCII output leaked into Table: %+v", entry)
		}
		if strings.Contains(entry.Returns, "|") || strings.Contains(entry.Returns, "`") {
			t.Errorf("unnormalized Returns cell in Table: %+v", entry)
		}
		modules[entry.Module]++
	}

	for _, required := range []string{"fs", "http", "json", "yaml", "csv", "sql", "ssh", "k8s"} {
		if count := modules[required]; count == 0 {
			t.Errorf("required module %q has zero documentation entries in Table", required)
		}
	}
}
