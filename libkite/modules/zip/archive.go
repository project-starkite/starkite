package zip

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"fmt"
	"io"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

// Archive is a Starlark value representing a zip archive path.
// Methods open the archive, perform the operation, and close it.
type Archive struct {
	path   string
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value    = (*Archive)(nil)
	_ starlark.HasAttrs = (*Archive)(nil)
)

func (a *Archive) String() string        { return fmt.Sprintf("zip.file(%q)", a.path) }
func (a *Archive) Type() string          { return "zip.archive" }
func (a *Archive) Freeze()               {} // immutable
func (a *Archive) Truth() starlark.Bool  { return starlark.Bool(a.path != "") }
func (a *Archive) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: zip.archive") }

func (a *Archive) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("zip.archive", name, a.methodBuiltin); handled {
		return v, err
	}

	if method := a.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (a *Archive) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "namelist":
		return starlark.NewBuiltin("zip.archive.namelist", a.namelistMethod)
	case "read":
		return starlark.NewBuiltin("zip.archive.read", a.readMethod)
	case "read_all":
		return starlark.NewBuiltin("zip.archive.read_all", a.readAllMethod)
	case "write":
		return starlark.NewBuiltin("zip.archive.write", a.writeMethod)
	case "write_all":
		return starlark.NewBuiltin("zip.archive.write_all", a.writeAllMethod)
	}
	return nil
}

func (a *Archive) AttrNames() []string {
	return []string{
		"namelist", "read", "read_all", "try_namelist", "try_read",
		"try_read_all", "try_write", "try_write_all", "write", "write_all",
	}
}

func (a *Archive) isDryRun() bool {
	return a.config != nil && a.config.DryRun
}

// namelistMethod returns the list of entry names in the archive.
// Usage: zip.file("archive.zip").namelist(match="")
func (a *Archive) namelistMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Match string `name:"match"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(a.path)); err != nil {
		return nil, err
	}

	reader, err := zip.OpenReader(a.path)
	if err != nil {
		return nil, fmt.Errorf("zip.namelist: %w", err)
	}
	defer reader.Close()

	names := make([]starlark.Value, 0, len(reader.File))
	for _, f := range reader.File {
		if p.Match != "" {
			matched, err := filepath.Match(p.Match, f.Name)
			if err != nil {
				return nil, fmt.Errorf("zip.namelist: invalid match pattern: %w", err)
			}
			if !matched {
				// Also try matching just the base name
				matched, _ = filepath.Match(p.Match, filepath.Base(f.Name))
				if !matched {
					continue
				}
			}
		}
		names = append(names, starlark.String(f.Name))
	}
	return starlark.NewList(names), nil
}

const maxZipDecompressBytes int64 = 256 << 20

func readBoundedZipEntry(rc io.Reader, limit int64, label string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: decompressed size exceeds maximum allowed (%d bytes)", label, maxZipDecompressBytes)
	}
	return data, nil
}

// readMethod reads a single entry from the archive.
// Usage: zip.file("archive.zip").read("entry.txt")
func (a *Archive) readMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Name string `name:"name" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(a.path)); err != nil {
		return nil, err
	}

	reader, err := zip.OpenReader(a.path)
	if err != nil {
		return nil, fmt.Errorf("zip.read: %w", err)
	}
	defer reader.Close()

	for _, f := range reader.File {
		if f.Name == p.Name {
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("zip.read: %w", err)
			}
			content, err := readBoundedZipEntry(rc, maxZipDecompressBytes, "zip.read")
			rc.Close()
			if err != nil {
				return nil, err
			}
			return starlark.Bytes(content), nil
		}
	}
	return nil, fmt.Errorf("zip.read: file %q not found in archive", p.Name)
}

// readAllMethod reads all entries from the archive.
// Usage: zip.file("archive.zip").read_all(match="", files=[])
func (a *Archive) readAllMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Match string   `name:"match"`
		Files []string `name:"files"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Match != "" && len(p.Files) > 0 {
		return nil, fmt.Errorf("zip.read_all: match and files are mutually exclusive")
	}

	if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(a.path)); err != nil {
		return nil, err
	}

	reader, err := zip.OpenReader(a.path)
	if err != nil {
		return nil, fmt.Errorf("zip.read_all: %w", err)
	}
	defer reader.Close()

	// Build file filter set if files kwarg given
	var fileSet map[string]bool
	if len(p.Files) > 0 {
		fileSet = make(map[string]bool, len(p.Files))
		for _, s := range p.Files {
			fileSet[s] = true
		}
	}

	dict := starlark.NewDict(len(reader.File))
	remaining := maxZipDecompressBytes
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}

		// Apply filter
		if p.Match != "" {
			matched, err := filepath.Match(p.Match, f.Name)
			if err != nil {
				return nil, fmt.Errorf("zip.read_all: invalid match pattern: %w", err)
			}
			if !matched {
				matched, _ = filepath.Match(p.Match, filepath.Base(f.Name))
				if !matched {
					continue
				}
			}
		}
		if fileSet != nil && !fileSet[f.Name] {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("zip.read_all: %w", err)
		}
		content, err := readBoundedZipEntry(rc, remaining, "zip.read_all")
		rc.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(content))
		dict.SetKey(starlark.String(f.Name), starlark.Bytes(content))
	}
	return dict, nil
}

// writeMethod writes a single file into a new zip archive.
// Usage: zip.file("output.zip").write("/path/to/file.txt", name="custom.txt")
func (a *Archive) writeMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Source string `name:"source" position:"0" required:"true"`
		Name   string `name:"name"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	sourcePath := p.Source
	entryName := p.Name
	if entryName == "" {
		entryName = filepath.Base(sourcePath)
	}

	if err := libkite.Check(thread, "fs", "write", "write", libkite.CanonicalizePath(a.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(sourcePath)); err != nil {
		return nil, err
	}

	if a.isDryRun() {
		return starlark.None, nil
	}

	srcFile, err := os.Open(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("zip.write: %w", err)
	}
	defer srcFile.Close()

	outFile, err := os.Create(a.path)
	if err != nil {
		return nil, fmt.Errorf("zip.write: %w", err)
	}

	w := zip.NewWriter(outFile)
	entry, err := w.Create(entryName)
	if err != nil {
		w.Close()
		outFile.Close()
		os.Remove(a.path)
		return nil, fmt.Errorf("zip.write: %w", err)
	}
	if _, err := io.Copy(entry, srcFile); err != nil {
		w.Close()
		outFile.Close()
		os.Remove(a.path)
		return nil, fmt.Errorf("zip.write: %w", err)
	}
	if err := w.Close(); err != nil {
		outFile.Close()
		os.Remove(a.path)
		return nil, fmt.Errorf("zip.write: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return nil, fmt.Errorf("zip.write: %w", err)
	}
	return starlark.None, nil
}

// writeAllMethod writes multiple files into a new zip archive.
// Usage: zip.file("output.zip").write_all(match="src/**/*.go", files=[], base_dir="", level=-1)
func (a *Archive) writeAllMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Match   string   `name:"match"`
		Files   []string `name:"files"`
		BaseDir string   `name:"base_dir"`
		Level   int      `name:"level"`
	}
	p.Level = flate.DefaultCompression
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Match != "" && len(p.Files) > 0 {
		return nil, fmt.Errorf("zip.write_all: match and files are mutually exclusive")
	}
	if p.Match == "" && len(p.Files) == 0 {
		return nil, fmt.Errorf("zip.write_all: must specify match or files")
	}

	if err := libkite.Check(thread, "fs", "write", "write", libkite.CanonicalizePath(a.path)); err != nil {
		return nil, err
	}

	// Resolve source files
	var sourcePaths []string
	if p.Match != "" {
		if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(p.Match)); err != nil {
			return nil, err
		}
		resolved, err := resolveGlob(p.Match)
		if err != nil {
			return nil, fmt.Errorf("zip.write_all: %w", err)
		}
		sourcePaths = resolved
	} else {
		sourcePaths = p.Files
	}

	// Check read permissions for all source files
	for _, sp := range sourcePaths {
		if err := libkite.Check(thread, "fs", "read", "read_file", libkite.CanonicalizePath(sp)); err != nil {
			return nil, err
		}
	}

	if a.isDryRun() {
		return starlark.None, nil
	}

	outFile, err := os.Create(a.path)
	if err != nil {
		return nil, fmt.Errorf("zip.write_all: %w", err)
	}

	w := zip.NewWriter(outFile)
	if p.Level != flate.DefaultCompression {
		w.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
			return flate.NewWriter(out, p.Level)
		})
	}

	for _, sp := range sourcePaths {
		entryName := sp
		if p.BaseDir != "" {
			rel, err := filepath.Rel(p.BaseDir, sp)
			if err == nil {
				entryName = rel
			}
		}

		if err := copyFileToZip(w, sp, entryName); err != nil {
			w.Close()
			outFile.Close()
			os.Remove(a.path)
			return nil, fmt.Errorf("zip.write_all: %w", err)
		}
	}

	if err := w.Close(); err != nil {
		outFile.Close()
		os.Remove(a.path)
		return nil, fmt.Errorf("zip.write_all: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return nil, fmt.Errorf("zip.write_all: %w", err)
	}
	return starlark.None, nil
}

func copyFileToZip(w *zip.Writer, srcPath, entryName string) error {
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	entry, err := w.Create(entryName)
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, srcFile)
	return err
}

// resolveGlob expands a glob pattern (including ** recursive wildcards) into matching file paths.
func resolveGlob(pattern string) ([]string, error) {
	if pattern == "" {
		return nil, nil
	}
	slashPat := filepath.ToSlash(pattern)
	if !strings.Contains(slashPat, "**") {
		return filepath.Glob(filepath.FromSlash(slashPat))
	}

	rawSegs := strings.Split(slashPat, "/")
	for _, seg := range rawSegs {
		if seg == "**" {
			continue
		}
		if _, err := stdpath.Match(seg, ""); err != nil {
			return nil, err
		}
	}

	firstGlob := -1
	for i, seg := range rawSegs {
		if strings.ContainsAny(seg, "*?[") {
			firstGlob = i
			break
		}
	}

	var root string
	if firstGlob <= 0 {
		root = "."
	} else {
		prefix := strings.Join(rawSegs[:firstGlob], "/")
		if prefix == "" {
			root = "/"
		} else if len(prefix) == 2 && prefix[1] == ':' {
			root = prefix + "/"
		} else {
			root = prefix
		}
	}
	patSegs := rawSegs[firstGlob:]
	fsRoot := filepath.FromSlash(root)

	if _, err := os.Stat(fsRoot); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var matches []string
	err := filepath.WalkDir(fsRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(fsRoot, p)
		if err != nil {
			return err
		}
		if matchGlobSegments(patSegs, strings.Split(filepath.ToSlash(rel), "/")) {
			matches = append(matches, p)
		}
		return nil
	})
	return matches, err
}

func matchGlobSegments(patSegs, pathSegs []string) bool {
	for len(patSegs) > 0 {
		if patSegs[0] == "**" {
			for len(patSegs) > 1 && patSegs[1] == "**" {
				patSegs = patSegs[1:]
			}
			if len(patSegs) == 1 {
				return true
			}
			for i := 0; i <= len(pathSegs); i++ {
				if matchGlobSegments(patSegs[1:], pathSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(pathSegs) == 0 {
			return false
		}
		segPat := strings.ReplaceAll(patSegs[0], "**", "*")
		matched, err := stdpath.Match(segPat, pathSegs[0])
		if err != nil || !matched {
			return false
		}
		patSegs = patSegs[1:]
		pathSegs = pathSegs[1:]
	}
	return len(pathSegs) == 0
}
