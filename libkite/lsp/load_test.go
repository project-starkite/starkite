package lsp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/M31-Labs/starlsp"

	"github.com/project-starkite/starkite/libkite"
)

func TestResolveInstalledModuleWithAndWithoutLock(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	v1Dir := filepath.Join(fakeHome, ".starkite", "modules", "acme", "tool@v1.0.0")
	v2Dir := filepath.Join(fakeHome, ".starkite", "modules", "acme", "tool@v2.0.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v2Dir, 0o755); err != nil {
		t.Fatal(err)
	}

	v1Entry := filepath.Join(v1Dir, libkite.EntryFile)
	v2Entry := filepath.Join(v2Dir, libkite.EntryFile)
	if err := os.WriteFile(filepath.Join(v1Dir, libkite.ManifestFile), []byte("name: tool\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Dir, libkite.ManifestFile), []byte("name: tool\nversion: 2.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v1Entry, []byte("def run(): pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Entry, []byte("def run(): pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := host(t).(starlsp.LoadResolver)

	// Test 1: Caller with mod.lock pinning acme/tool to v2.0.0
	pinnedDir := t.TempDir()
	lock := &libkite.Lock{
		Version: 1,
		Modules: map[string]libkite.LockedModule{
			"acme/tool": {Rev: "v2.0.0"},
		},
	}
	if err := lock.Save(pinnedDir); err != nil {
		t.Fatalf("lock.Save: %v", err)
	}

	got, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "acme/tool",
		From:   filepath.Join(pinnedDir, "main.star"),
	})
	if !ok {
		t.Fatalf("ResolveLoad failed for pinned module")
	}
	if got != v2Entry {
		t.Errorf("got %q, want pinned %q", got, v2Entry)
	}

	// Test 2: Caller without lockfile accepts installed revision
	unpinnedDir := t.TempDir()
	gotUnpinned, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "acme/tool",
		From:   filepath.Join(unpinnedDir, "main.star"),
	})
	if !ok {
		t.Fatalf("ResolveLoad failed for unpinned module")
	}
	if gotUnpinned != v1Entry && gotUnpinned != v2Entry {
		t.Errorf("got %q, want either installed revision", gotUnpinned)
	}

	// Test 3: Unknown module returns false
	if _, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "acme/unknown",
		From:   filepath.Join(unpinnedDir, "main.star"),
	}); ok {
		t.Error("expected unknown module in acme namespace to fail resolution")
	}

	// Test 4: Unknown namespace returns false
	if _, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "nonexistent/tool",
		From:   filepath.Join(unpinnedDir, "main.star"),
	}); ok {
		t.Error("expected non-existent namespace to fail resolution")
	}
}

func TestResolveInstalledModule_RejectsTraversalAndRespectsWorkspaceBoundary(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	v1Dir := filepath.Join(fakeHome, ".starkite", "modules", "acme", "tool@v1.0.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, libkite.ManifestFile), []byte("name: tool\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, libkite.EntryFile), []byte("def run(): pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := host(t).(starlsp.LoadResolver)

	parentDir := t.TempDir()
	parentLock := &libkite.Lock{
		Version: 1,
		Modules: map[string]libkite.LockedModule{
			"acme/tool": {Rev: "../../etc"},
		},
	}
	if err := parentLock.Save(parentDir); err != nil {
		t.Fatal(err)
	}

	workspaceDir := filepath.Join(parentDir, "repo")
	subDir := filepath.Join(workspaceDir, "sub")
	if err := os.MkdirAll(filepath.Join(workspaceDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "../etc/passwd",
		From:   filepath.Join(subDir, "main.star"),
	}); ok {
		t.Error("expected traversal identity to be rejected")
	}

	// Workspace .git boundary prevents ancestor traversal from inheriting parentDir/mod.lock.
	got, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "acme/tool",
		From:   filepath.Join(subDir, "main.star"),
	})
	if !ok || got != filepath.Join(v1Dir, libkite.EntryFile) {
		t.Errorf("expected workspace boundary to isolate mod.lock traversal; got (%q, %v)", got, ok)
	}

	// A governing lockfile pinning a traversal revision rejects the load directly.
	if err := parentLock.Save(subDir); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "acme/tool",
		From:   filepath.Join(subDir, "main.star"),
	}); ok {
		t.Error("expected mod.lock with traversal rev to fail resolution")
	}
}

func TestResolveLoadWindowsBackslashAndManifestChecks(t *testing.T) {
	dir := t.TempDir()
	h := host(t).(starlsp.LoadResolver)

	// Valid directory module with both mod.yaml and main.star
	modDir := filepath.Join(dir, "modules", "greeter")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modEntry := filepath.Join(modDir, libkite.EntryFile)
	if err := os.WriteFile(filepath.Join(modDir, libkite.ManifestFile), []byte("name: greeter\nversion: 0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modEntry, []byte("def greet(): pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single file helper in parent dir
	helper := filepath.Join(dir, "helper.star")
	if err := os.WriteFile(helper, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Windows-style relative directory ref
	gotMod, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: `.\modules\greeter`,
		From:   filepath.Join(dir, "app.star"),
	})
	if !ok || gotMod != modEntry {
		t.Errorf(`ResolveLoad(.\modules\greeter) = (%q, %v), want (%q, true)`, gotMod, ok, modEntry)
	}

	// Windows-style parent relative file ref
	gotHelper, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: `..\helper.star`,
		From:   filepath.Join(subDir, "app.star"),
	})
	if !ok || gotHelper != helper {
		t.Errorf(`ResolveLoad(..\helper.star) = (%q, %v), want (%q, true)`, gotHelper, ok, helper)
	}

	// Directory with main.star but NO mod.yaml must be rejected (matches runtime loader)
	noManifestDir := filepath.Join(dir, "no_manifest")
	if err := os.MkdirAll(noManifestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noManifestDir, libkite.EntryFile), []byte("def f(): pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "./no_manifest",
		From:   filepath.Join(dir, "app.star"),
	}); ok {
		t.Errorf("expected directory without mod.yaml to fail resolution, got (%q, true)", got)
	}

	// Directory with mod.yaml but NO main.star must be rejected
	noEntryDir := filepath.Join(dir, "no_entry")
	if err := os.MkdirAll(noEntryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noEntryDir, libkite.ManifestFile), []byte("name: no_entry\nversion: 0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := h.ResolveLoad(starlsp.LoadRequest{
		Target: "./no_entry",
		From:   filepath.Join(dir, "app.star"),
	}); ok {
		t.Errorf("expected directory without main.star to fail resolution, got (%q, true)", got)
	}
}
