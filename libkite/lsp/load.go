package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/M31-Labs/starlsp"

	"github.com/project-starkite/starkite/libkite"
)

// ResolveLoad maps a load() reference to a file on disk.
//
// This is the most dialect-specific answer Starkite gives the language server.
// The reference grammar is the runtime loader's: a path reference resolves
// relative to the caller, and a bare "namespace/name" is an installed identity
// resolved from the version-addressed module cache, pinned by mod.lock when one
// governs the caller.
func (h *Host) ResolveLoad(req starlsp.LoadRequest) (resolved string, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("ResolveLoad", r)
			resolved, ok = "", false
		}
	}()
	target := strings.TrimSpace(req.Target)
	if target == "" || req.From == "" {
		return "", false
	}
	callerDir := filepath.Dir(req.From)

	if libkite.IsPathRef(target) {
		candidate := target
		if !filepath.IsAbs(candidate) && filepath.VolumeName(candidate) == "" {
			rel := filepath.FromSlash(strings.ReplaceAll(candidate, "\\", "/"))
			candidate = filepath.Join(callerDir, rel)
		}
		return resolveModuleDir(candidate)
	}

	// A bare .star name with no path prefix is an error in the runtime, so it
	// is not a link here either.
	if strings.HasSuffix(target, ".star") {
		return "", false
	}
	if !strings.Contains(target, "/") {
		return "", false // a built-in module has no file
	}
	return resolveInstalledModule(callerDir, target)
}

// resolveModuleDir accepts a directory holding mod.yaml and main.star, or a .star file.
func resolveModuleDir(candidate string) (string, bool) {
	if info, err := os.Stat(candidate); err == nil {
		if info.IsDir() {
			manifest := filepath.Join(candidate, libkite.ManifestFile)
			if mInfo, err := os.Stat(manifest); err != nil || mInfo.IsDir() {
				return "", false
			}
			entry := filepath.Join(candidate, libkite.EntryFile)
			if eInfo, err := os.Stat(entry); err != nil || eInfo.IsDir() {
				return "", false
			}
			return entry, true
		}
		return candidate, true
	}
	starPath := candidate + ".star"
	if info, err := os.Stat(starPath); err == nil && !info.IsDir() {
		return starPath, true
	}
	return "", false
}

// resolveInstalledModule finds "namespace/name" in the module cache, honouring
// the revision mod.lock pins when the caller is governed by one.
func resolveInstalledModule(callerDir, identity string) (string, bool) {
	root := moduleCacheRoot()
	if root == "" {
		return "", false
	}
	namespace, name, ok := strings.Cut(identity, "/")
	if !ok || !libkite.IsSafeModuleSegment(namespace) || !libkite.IsSafeModuleSegment(name) {
		return "", false
	}
	nsDir := filepath.Join(root, namespace)

	if rev, ok := lockedRevision(callerDir, identity); ok {
		if !libkite.IsSafeModuleSegment(rev) {
			return "", false
		}
		pinned := filepath.Join(nsDir, fmt.Sprintf("%s@%s", name, rev))
		if entry, ok := resolveModuleDir(pinned); ok {
			return entry, true
		}
	}

	// No lock, or the pinned revision is absent: accept any installed revision.
	entries, err := os.ReadDir(nsDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName, _ := libkite.SplitModuleRev(e.Name())
		if dirName != name {
			continue
		}
		if entry, ok := resolveModuleDir(filepath.Join(nsDir, e.Name())); ok {
			return entry, true
		}
	}
	return "", false
}

// lockedRevision reads the revision mod.lock pins for an identity, searching
// upward from the caller for the lockfile that governs it within workspace boundaries.
func lockedRevision(startDir, identity string) (string, bool) {
	dir := filepath.Clean(startDir)
	home, _ := os.UserHomeDir()
	for range 32 {
		if lock, err := libkite.LoadLock(dir); err == nil && lock != nil {
			if m, ok := lock.Modules[identity]; ok && m.Rev != "" {
				return m.Rev, true
			}
			break
		}
		if (home != "" && dir == home) || isWorkspaceRootBoundary(dir) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func isWorkspaceRootBoundary(dir string) bool {
	for _, marker := range []string{libkite.ManifestFile, ".git", ".jj"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// moduleCacheRoot is where installed modules live.
func moduleCacheRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".starkite", "modules")
}
