// Package manager provides module installation and management for starkite.
package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/project-starkite/starkite/libkite"
)

// Manager handles module installation, updates, and removal. Installed modules
// live directly under the modules root as <namespace>/<name>/.
type Manager struct {
	rootDir string // ~/.starkite/modules/
}

// InstallOptions holds options for module installation.
type InstallOptions struct {
	Name  string // Custom name for the module (default: inferred from repo)
	Force bool   // Overwrite existing module
}

// ModuleInfo holds information about an installed module.
type ModuleInfo struct {
	Namespace string
	Name      string
	// Rev is the immutable revision the cache directory is keyed by: the commit
	// SHA for a git source, or the content hash for a local source.
	Rev string
	// Hash is the portable content hash of the installed tree ("sha256:...").
	Hash        string
	Type        string // "starlark"
	Path        string
	Repository  string
	Version     string
	Description string
	EntryPoint  string
}

// VerifyResult reports the integrity check for one installed module revision.
type VerifyResult struct {
	Identity string
	Rev      string
	Path     string
	OK       bool
	Reason   string // populated when OK is false
}

// New creates a new module manager.
// If rootDir is empty, uses ~/.starkite/modules/
func New(rootDir string) (*Manager, error) {
	if rootDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot determine home directory: %w", err)
		}
		rootDir = filepath.Join(home, ".starkite", "modules")
	}

	if err := os.MkdirAll(rootDir, 0755); err != nil {
		if info, statErr := os.Stat(rootDir); statErr == nil && info.IsDir() {
			return &Manager{rootDir: rootDir}, nil
		}
		if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
			return &Manager{rootDir: rootDir}, nil
		}
		return nil, fmt.Errorf("cannot create directory %s: %w", rootDir, err)
	}

	return &Manager{rootDir: rootDir}, nil
}

// ModulesDir returns the root modules directory path.
func (m *Manager) ModulesDir() string {
	return m.rootDir
}

// Install installs a starlark module from a git repository or a local directory.
// The module's identity (namespace/name) comes from its mod.yaml; the install
// source only supplies a fallback namespace (the git org) and provenance.
func (m *Manager) Install(source string, opts InstallOptions) (*ModuleInfo, error) {
	// Stage the module in a temp dir so its manifest can be read before deciding
	// where it lands.
	staging, err := os.MkdirTemp("", "starkite-install-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create staging dir: %w", err)
	}
	defer os.RemoveAll(staging)

	var repo, version, sourceNamespace, commit string
	if isLocalPath(source) {
		// Local directory install — copy the tree.
		abs, err := filepath.Abs(expandHome(source))
		if err != nil {
			return nil, fmt.Errorf("cannot resolve path: %w", err)
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("local module source must be an existing directory: %s", source)
		}
		if err := copyDir(abs, staging); err != nil {
			return nil, fmt.Errorf("failed to copy local module: %w", err)
		}
		repo = abs
	} else {
		// Git install — clone into staging.
		repo, version = ParseSource(source)
		// Only a hosted repo (https/ssh/git@) carries a meaningful org to use
		// as the fallback namespace; file:// and bare local clones do not.
		if isHostedRepo(repo) {
			sourceNamespace, _ = InferNamespaceName(repo)
		}
		if err := GitClone(context.Background(), repo, version, staging); err != nil {
			return nil, fmt.Errorf("failed to clone repository: %w", err)
		}
		// Capture the commit as the immutable revision (commit-not-tag), even
		// when a tag or branch was requested.
		var err error
		commit, err = GitGetCurrentCommit(context.Background(), staging)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve commit for %s: %w", repo, err)
		}
		if version == "" {
			version = commit
		}
		// The installed module is the source tree, not a working clone — drop
		// the .git directory.
		os.RemoveAll(filepath.Join(staging, ".git"))
	}

	// Read the author's manifest — the source of truth for identity.
	manifest, err := parseStarlarkManifest(staging)
	if err != nil {
		return nil, fmt.Errorf("invalid module: %w", err)
	}

	namespace, name, err := resolveIdentity(manifest, sourceNamespace, opts.Name)
	if err != nil {
		return nil, err
	}

	if err := m.validateModule(staging); err != nil {
		return nil, fmt.Errorf("invalid module structure: %w", err)
	}

	// Key the cache directory by an immutable revision: the commit SHA for a git
	// source, or the content hash for a local source. The cache is write-once —
	// a given revision is installed exactly once.
	rev := commit
	if rev == "" {
		h, err := libkite.HashModuleTree(staging)
		if err != nil {
			return nil, fmt.Errorf("failed to hash module: %w", err)
		}
		rev = strings.TrimPrefix(h, "sha256:")
		if len(rev) > 16 {
			rev = rev[:16]
		}
	}

	destPath := filepath.Join(m.rootDir, namespace, name+"@"+rev)
	if _, err := os.Stat(destPath); err == nil {
		// This exact revision is already cached. Reinstalling identical content is
		// a no-op unless forced, provided the cached tree passes verification.
		if !opts.Force {
			validCache := m.validateModule(destPath) == nil
			if validCache {
				if prov, pErr := ReadProvenance(destPath); pErr == nil && prov != nil && prov.Hash != "" {
					validCache = libkite.VerifyTree(destPath, prov.Hash) == nil
				}
			}
			if validCache {
				return m.starlarkInfo(namespace, name+"@"+rev, destPath), nil
			}
		}
		if err := os.RemoveAll(destPath); err != nil {
			return nil, fmt.Errorf("failed to remove existing module: %w", err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create namespace directory: %w", err)
	}
	if err := os.Rename(staging, destPath); err != nil {
		// Rename can fail across filesystems; stage into a sibling temp dir first for atomic swap.
		tmpDest, tmpErr := os.MkdirTemp(filepath.Dir(destPath), ".tmp-install-*")
		if tmpErr != nil {
			return nil, fmt.Errorf("failed to create temp install dir: %w", tmpErr)
		}
		if err := copyDir(staging, tmpDest); err != nil {
			_ = os.RemoveAll(tmpDest)
			return nil, fmt.Errorf("failed to install module: %w", err)
		}
		if err := os.Rename(tmpDest, destPath); err != nil {
			_ = os.RemoveAll(tmpDest)
			return nil, fmt.Errorf("failed to finalize module install: %w", err)
		}
	}

	// Compute the portable content hash and a machine-local stat fingerprint of
	// the installed tree for later verification. Both exclude the receipt itself,
	// so they are stable once written.
	hash, err := libkite.HashModuleTree(destPath)
	if err != nil {
		return nil, fmt.Errorf("failed to hash installed module: %w", err)
	}
	fingerprint, err := libkite.FingerprintTree(destPath)
	if err != nil {
		return nil, fmt.Errorf("failed to fingerprint installed module: %w", err)
	}

	// Record an install receipt — never overwrite the author's mod.yaml.
	prov := &Provenance{
		Namespace:     namespace,
		Name:          name,
		Source:        repo,
		Version:       version,
		Rev:           rev,
		Hash:          hash,
		Fingerprint:   fingerprint,
		InstalledFrom: source,
	}
	if err := WriteProvenance(destPath, prov); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to write install receipt: %v\n", err)
	}

	return &ModuleInfo{
		Namespace:   namespace,
		Name:        name,
		Rev:         rev,
		Hash:        hash,
		Type:        "starlark",
		Path:        destPath,
		Repository:  repo,
		Version:     version,
		Description: manifest.Description,
		EntryPoint:  filepath.Join(destPath, libkite.EntryFile),
	}, nil
}

// resolveIdentity determines the module's (namespace, name). Name comes from the
// manifest (required). Namespace resolves in order: manifest, then the source
// (git org), then an explicit --as "namespace/name". An explicit namespace must
// not conflict with the manifest's.
func resolveIdentity(manifest *libkite.ModuleManifest, sourceNamespace, asOpt string) (namespace, name string, err error) {
	var asNamespace, asName string
	if asOpt != "" {
		if ns, n, ok := strings.Cut(asOpt, "/"); ok {
			asNamespace, asName = ns, n
		} else {
			asName = asOpt
		}
	}

	name = manifest.Name
	if name == "" {
		name = asName
	}
	if name == "" {
		return "", "", fmt.Errorf("mod.yaml is missing required field: name")
	}

	namespace = manifest.Namespace
	switch {
	case namespace == "":
		namespace = firstNonEmpty(asNamespace, sourceNamespace)
	case asNamespace != "" && asNamespace != namespace:
		return "", "", fmt.Errorf("--as namespace %q conflicts with manifest namespace %q", asNamespace, namespace)
	case sourceNamespace != "" && sourceNamespace != namespace:
		return "", "", fmt.Errorf("source org %q does not match manifest namespace %q", sourceNamespace, namespace)
	}

	if namespace == "" {
		return "", "", fmt.Errorf("module %q has no namespace; declare it in mod.yaml or install with --as <namespace>/<name>", name)
	}
	if !libkite.IsSafeModuleSegment(namespace) {
		return "", "", fmt.Errorf("invalid module namespace %q: must not contain path separators or '..'", namespace)
	}
	if !libkite.IsSafeModuleSegment(name) {
		return "", "", fmt.Errorf("invalid module name %q: must not contain path separators or '..'", name)
	}
	return namespace, name, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// isHostedRepo reports whether a repo reference points at a network git host
// (and therefore carries an org usable as a fallback namespace). file:// and
// local paths do not.
func isHostedRepo(repo string) bool {
	if strings.HasPrefix(repo, "git@") ||
		strings.HasPrefix(repo, "https://") ||
		strings.HasPrefix(repo, "http://") ||
		strings.HasPrefix(repo, "ssh://") {
		return true
	}
	// "host/org/repo" shape (dotted first segment), no scheme.
	if first, _, ok := strings.Cut(repo, "/"); ok && strings.Contains(first, ".") {
		return true
	}
	return false
}

func splitSafeRef(ref string) (string, string, error) {
	ns, name, ok := strings.Cut(ref, "/")
	if !ok || !libkite.IsSafeModuleSegment(ns) || !libkite.IsSafeModuleSegment(name) {
		return "", "", fmt.Errorf("invalid module reference %q", ref)
	}
	return ns, name, nil
}

// Update fetches the latest revision of an installed module and adds it to the
// cache. ref is "namespace/name". Cached revisions are immutable, so an update
// installs a new revision alongside any existing ones rather than mutating in
// place.
func (m *Manager) Update(ref string) (*ModuleInfo, error) {
	ns, name, err := splitSafeRef(ref)
	if err != nil {
		return nil, fmt.Errorf("module %q not installed: %w", ref, err)
	}
	dirs, err := m.installedRevDirs(ns, name)
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, fmt.Errorf("module %q not installed", ref)
	}

	// Recover the original install source from any installed revision's receipt.
	var source string
	for _, d := range dirs {
		if prov, err := ReadProvenance(filepath.Join(m.rootDir, ns, d)); err == nil && prov != nil {
			source = prov.InstalledFrom
			break
		}
	}
	if source == "" {
		return nil, fmt.Errorf("cannot update %q: no install source recorded; reinstall it", ref)
	}

	return m.Install(source, InstallOptions{})
}

// Remove removes an installed module. ref is "namespace/name". With an empty
// rev every cached revision is removed; otherwise only the revision matching
// rev (full id or unique prefix).
func (m *Manager) Remove(ref, rev string) error {
	ns, name, err := splitSafeRef(ref)
	if err != nil {
		return fmt.Errorf("module %q not installed: %w", ref, err)
	}
	if rev != "" && !libkite.IsSafeModuleSegment(rev) {
		return fmt.Errorf("invalid module revision %q", rev)
	}

	if rev != "" {
		info, err := m.Resolve(ref, rev)
		if err != nil {
			return err
		}
		if err := os.RemoveAll(info.Path); err != nil {
			return err
		}
		pruneEmptyDir(filepath.Join(m.rootDir, ns))
		return nil
	}

	dirs, err := m.installedRevDirs(ns, name)
	if err != nil {
		return err
	}
	if len(dirs) == 0 {
		return fmt.Errorf("module %q not installed", ref)
	}
	for _, d := range dirs {
		if err := os.RemoveAll(filepath.Join(m.rootDir, ns, d)); err != nil {
			return err
		}
	}
	// Prune the namespace directory if now empty.
	pruneEmptyDir(filepath.Join(m.rootDir, ns))
	return nil
}

// Verify re-hashes installed modules and compares against the content hash
// recorded at install, detecting on-disk tampering or corruption. With an empty
// ref it checks every installed module; with a "namespace/name" it checks every
// revision of that module; with a rev it checks only the matching revision.
// This is the full-content check; the run-time fast path uses the stat
// fingerprint instead.
func (m *Manager) Verify(ref, rev string) ([]VerifyResult, error) {
	var targets []*ModuleInfo
	switch {
	case ref == "":
		all, err := m.List()
		if err != nil {
			return nil, err
		}
		targets = all
	case rev != "":
		info, err := m.Resolve(ref, rev)
		if err != nil {
			return nil, err
		}
		targets = []*ModuleInfo{info}
	default:
		revs, err := m.Revisions(ref)
		if err != nil {
			return nil, err
		}
		if len(revs) == 0 {
			return nil, fmt.Errorf("module %q not installed", ref)
		}
		targets = revs
	}

	results := make([]VerifyResult, 0, len(targets))
	for _, info := range targets {
		identity := info.Name
		if info.Namespace != "" {
			identity = info.Namespace + "/" + info.Name
		}
		res := VerifyResult{Identity: identity, Rev: info.Rev, Path: info.Path, OK: true}

		prov, err := ReadProvenance(info.Path)
		switch {
		case err != nil:
			res.OK, res.Reason = false, fmt.Sprintf("cannot read receipt: %v", err)
		case prov == nil || prov.Hash == "":
			res.OK, res.Reason = false, "no recorded hash; reinstall to record one"
		default:
			if vErr := libkite.VerifyTree(info.Path, prov.Hash); vErr != nil {
				res.OK, res.Reason = false, vErr.Error()
			}
		}
		results = append(results, res)
	}
	return results, nil
}

// validateModule checks that the module has a valid structure: a mod.yaml
// manifest and the fixed main.star entry file at its root.
func (m *Manager) validateModule(modulePath string) error {
	if err := filepath.WalkDir(modulePath, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not permitted in modules: %s", d.Name())
		}
		return nil
	}); err != nil {
		return err
	}
	if !fileExists(filepath.Join(modulePath, metadataFile)) {
		return fmt.Errorf("module is missing %s at its root", metadataFile)
	}
	if !fileExists(filepath.Join(modulePath, libkite.EntryFile)) {
		return fmt.Errorf("module is missing its %s entry file", libkite.EntryFile)
	}
	return nil
}

// parseStarlarkManifest reads and validates the mod.yaml of a starlark
// module directory, returning its declared identity and configuration.
func parseStarlarkManifest(dir string) (*libkite.ModuleManifest, error) {
	return libkite.LoadModuleManifest(dir)
}
