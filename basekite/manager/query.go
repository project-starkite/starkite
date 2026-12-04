package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/project-starkite/starkite/libkite"
)

// List returns all installed modules.
func (m *Manager) List() ([]*ModuleInfo, error) {
	return m.listStarlarkModules()
}

// listStarlarkModules lists all installed starlark modules. Modules live under
// <namespace>/<name>/.
func (m *Manager) listStarlarkModules() ([]*ModuleInfo, error) {
	nsEntries, err := os.ReadDir(m.rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read starlark modules directory: %w", err)
	}

	var modules []*ModuleInfo
	for _, ns := range nsEntries {
		if !ns.IsDir() {
			continue
		}
		nsDir := filepath.Join(m.rootDir, ns.Name())
		modEntries, err := os.ReadDir(nsDir)
		if err != nil {
			continue
		}
		for _, mod := range modEntries {
			if !mod.IsDir() {
				continue
			}
			modulePath := filepath.Join(nsDir, mod.Name())
			modules = append(modules, m.starlarkInfo(ns.Name(), mod.Name(), modulePath))
		}
	}

	return modules, nil
}

// starlarkInfo builds a ModuleInfo for an installed starlark module by reading
// its manifest. dirName is the cache directory name "<name>@<rev>".
func (m *Manager) starlarkInfo(namespace, dirName, modulePath string) *ModuleInfo {
	name, rev := libkite.SplitModuleRev(dirName)
	info := &ModuleInfo{
		Namespace: namespace,
		Name:      name,
		Rev:       rev,
		Type:      "starlark",
		Path:      modulePath,
	}
	if manifest, err := parseStarlarkManifest(modulePath); err == nil {
		info.Version = manifest.Version
		info.Description = manifest.Description
		info.EntryPoint = filepath.Join(modulePath, libkite.EntryFile)
	}
	if prov, err := ReadProvenance(modulePath); err == nil && prov != nil {
		info.Repository = prov.Source
		info.Hash = prov.Hash
		if info.Version == "" {
			info.Version = prov.Version
		}
	}
	return info
}

// installedRevDirs returns the cache directory names under <rootDir>/<ns> whose
// module name matches name. Each entry is a version-addressed "<name>@<rev>"
// directory (or a bare "<name>" for an unversioned install).
func (m *Manager) installedRevDirs(ns, name string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(m.rootDir, ns))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if n, _ := libkite.SplitModuleRev(e.Name()); n == name {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs, nil
}

// Get returns information about a specific module. ref is "namespace/name". When
// more than one revision is installed the reference is ambiguous and the caller
// must pin a revision in mod.lock.
func (m *Manager) Get(ref string) (*ModuleInfo, error) {
	ns, name, err := splitSafeRef(ref)
	if err != nil {
		return nil, fmt.Errorf("module %q not installed: %w", ref, err)
	}
	dirs, err := m.installedRevDirs(ns, name)
	if err != nil {
		return nil, err
	}
	switch len(dirs) {
	case 0:
		return nil, fmt.Errorf("module %q not installed", ref)
	case 1:
		return m.starlarkInfo(ns, dirs[0], filepath.Join(m.rootDir, ns, dirs[0])), nil
	default:
		return nil, fmt.Errorf("module %q has multiple installed revisions; pin one in mod.lock", ref)
	}
}

// Revisions returns every installed revision of a module identity
// ("namespace/name"), in directory order. It is empty when none are installed.
// Revisions of one identity coexist because the cache is version-addressed and
// write-once.
func (m *Manager) Revisions(ref string) ([]*ModuleInfo, error) {
	ns, name, err := splitSafeRef(ref)
	if err != nil {
		return nil, err
	}
	dirs, err := m.installedRevDirs(ns, name)
	if err != nil {
		return nil, err
	}
	infos := make([]*ModuleInfo, 0, len(dirs))
	for _, d := range dirs {
		infos = append(infos, m.starlarkInfo(ns, d, filepath.Join(m.rootDir, ns, d)))
	}
	return infos, nil
}

// Resolve selects a single installed revision of ref ("namespace/name"). With an
// empty rev it returns the most recently installed revision; otherwise the
// revision whose id equals rev or is uniquely prefixed by it. It errors when
// nothing matches or a prefix is ambiguous.
func (m *Manager) Resolve(ref, rev string) (*ModuleInfo, error) {
	if rev != "" && !libkite.IsSafeModuleSegment(rev) {
		return nil, fmt.Errorf("invalid module revision %q", rev)
	}
	revs, err := m.Revisions(ref)
	if err != nil {
		return nil, err
	}
	if len(revs) == 0 {
		return nil, fmt.Errorf("module %q not installed", ref)
	}

	if rev == "" {
		return newestRevision(revs), nil
	}

	var matches []*ModuleInfo
	for _, info := range revs {
		if info.Rev == rev || strings.HasPrefix(info.Rev, rev) {
			matches = append(matches, info)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("module %q has no installed revision %q", ref, rev)
	case 1:
		return matches[0], nil
	default:
		return nil, fmt.Errorf("revision %q of %q is ambiguous; use a longer prefix", rev, ref)
	}
}

// newestRevision returns the revision whose cache directory was modified most
// recently — i.e. the most recently installed.
func newestRevision(revs []*ModuleInfo) *ModuleInfo {
	newest := revs[0]
	newestMod := dirModTime(newest.Path)
	for _, info := range revs[1:] {
		if t := dirModTime(info.Path); t.After(newestMod) {
			newest, newestMod = info, t
		}
	}
	return newest
}

func dirModTime(path string) time.Time {
	if fi, err := os.Stat(path); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}
