package k8s

import (
	"sort"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

func TestModuleName(t *testing.T) {
	m := New()
	if m.Name() != "k8s" {
		t.Errorf("Name() = %q, want %q", m.Name(), "k8s")
	}
}

func TestModuleFactoryMethod(t *testing.T) {
	m := New()
	if m.FactoryMethod() != "config" {
		t.Errorf("FactoryMethod() = %q, want %q", m.FactoryMethod(), "config")
	}
}

func TestModuleLoad(t *testing.T) {
	m := New()
	config := &libkite.ModuleConfig{}

	result, err := m.Load(config)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	k8sModule, ok := result["k8s"]
	if !ok {
		t.Fatal("Load() did not return 'k8s' key")
	}
	if k8sModule == nil {
		t.Fatal("k8s module is nil")
	}
}

func TestModuleLoadIdempotent(t *testing.T) {
	m := New()
	config := &libkite.ModuleConfig{}

	result1, _ := m.Load(config)
	result2, _ := m.Load(config)

	if result1["k8s"] != result2["k8s"] {
		t.Error("Load() should return the same module on subsequent calls")
	}
}

func TestModuleDescription(t *testing.T) {
	m := New()
	desc := m.Description()
	if desc == "" {
		t.Error("Description() returned empty string")
	}
}

func TestModuleAliases(t *testing.T) {
	m := New()
	if m.Aliases() != nil {
		t.Error("Aliases() should return nil")
	}
}

func loadK8sModule(t *testing.T) starlark.HasAttrs {
	t.Helper()
	m := New()
	result, err := m.Load(&libkite.ModuleConfig{})
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	return result["k8s"].(starlark.HasAttrs)
}

// TestModuleTryAttr verifies that try_ variants of builtin methods resolve
// to *starlark.Builtin from the loaded module.
func TestModuleTryAttr(t *testing.T) {
	mod := loadK8sModule(t)

	tryMethods := []string{
		"try_get", "try_apply", "try_deploy", "try_list",
		"try_delete", "try_scale", "try_logs", "try_exec",
		"try_config", "try_yaml", "try_resize", "try_debug_pod",
		"try_debug_node", "try_triage",
		"try_route", "try_validate", "try_diff", "try_evict",
		"try_events", "try_controller",
	}

	for _, name := range tryMethods {
		v, err := mod.Attr(name)
		if err != nil {
			t.Errorf("Attr(%q) error: %v", name, err)
			continue
		}
		if v == nil {
			t.Errorf("Attr(%q) returned nil", name)
			continue
		}
		if _, ok := v.(*starlark.Builtin); !ok {
			t.Errorf("Attr(%q) returned %T, want *starlark.Builtin", name, v)
		}
	}
}

// TestModuleTryAttrNames verifies that AttrNames includes try_ variants for
// builtins but NOT for non-builtins like obj (starlarkstruct.Module).
func TestModuleTryAttrNames(t *testing.T) {
	mod := loadK8sModule(t)
	names := mod.AttrNames()

	if !sort.StringsAreSorted(names) {
		t.Fatal("AttrNames() is not sorted")
	}

	nameSet := make(map[string]bool, len(names))
	for _, n := range names {
		nameSet[n] = true
	}

	// obj is a starlarkstruct.Module; finalizer/condition are sub-namespace objects — no try_ wrappers.
	for _, prop := range []string{"obj", "finalizer", "condition"} {
		if nameSet["try_"+prop] {
			t.Errorf("AttrNames() should not contain try_%s", prop)
		}
		if !nameSet[prop] {
			t.Errorf("AttrNames() should contain %s", prop)
		}
	}
	if nameSet["control"] {
		t.Error("AttrNames() should not contain removed k8s.control")
	}

	// config and yaml are builtins — should have try_ variants
	for _, name := range []string{"config", "yaml", "get", "apply"} {
		if !nameSet[name] {
			t.Errorf("AttrNames() missing %q", name)
		}
		tryName := "try_" + name
		if !nameSet[tryName] {
			t.Errorf("AttrNames() missing %q", tryName)
		}
	}
}

// TestModuleTryNonexistent verifies that try_ of a nonexistent method returns (nil, nil).
func TestModuleTryNonexistent(t *testing.T) {
	mod := loadK8sModule(t)

	v, err := mod.Attr("try_nonexistent")
	if err != nil {
		t.Fatalf("Attr(\"try_nonexistent\") error: %v", err)
	}
	if v != nil {
		t.Fatalf("Attr(\"try_nonexistent\") = %v, want nil", v)
	}
}

// TestModuleDirectAttrUnchanged verifies that direct method lookups still work:
// get, apply, config return *starlark.Builtin, obj returns *starlarkstruct.Module.
func TestModuleDirectAttrUnchanged(t *testing.T) {
	mod := loadK8sModule(t)

	// Builtins
	for _, name := range []string{"get", "apply", "config", "yaml", "controller"} {
		v, err := mod.Attr(name)
		if err != nil {
			t.Errorf("Attr(%q) error: %v", name, err)
			continue
		}
		if v == nil {
			t.Errorf("Attr(%q) returned nil", name)
			continue
		}
		if _, ok := v.(*starlark.Builtin); !ok {
			t.Errorf("Attr(%q) returned %T, want *starlark.Builtin", name, v)
		}
	}

	// removed control must be nil
	if v, err := mod.Attr("control"); err != nil || v != nil {
		t.Fatalf("Attr(\"control\") = (%v, %v), want (nil, nil)", v, err)
	}

	// obj should be starlarkstruct.Module
	v, err := mod.Attr("obj")
	if err != nil {
		t.Fatalf("Attr(\"obj\") error: %v", err)
	}
	if _, ok := v.(*starlarkstruct.Module); !ok {
		t.Fatalf("Attr(\"obj\") returned %T, want *starlarkstruct.Module", v)
	}

	// finalizer and condition should expose sub-namespaces with try_ attrs
	finVal, err := mod.Attr("finalizer")
	if err != nil {
		t.Fatalf("Attr(\"finalizer\") error: %v", err)
	}
	fin, ok := finVal.(*K8sFinalizer)
	if !ok {
		t.Fatalf("Attr(\"finalizer\") = %T, want *K8sFinalizer", finVal)
	}
	if tryAdd, err := fin.Attr("try_add"); err != nil || tryAdd == nil {
		t.Fatalf("finalizer.try_add = (%v, %v), want non-nil", tryAdd, err)
	}

	condVal, err := mod.Attr("condition")
	if err != nil {
		t.Fatalf("Attr(\"condition\") error: %v", err)
	}
	cond, ok := condVal.(*K8sCondition)
	if !ok {
		t.Fatalf("Attr(\"condition\") = %T, want *K8sCondition", condVal)
	}
	if trySet, err := cond.Attr("try_set"); err != nil || trySet == nil {
		t.Fatalf("condition.try_set = (%v, %v), want non-nil", trySet, err)
	}
}
