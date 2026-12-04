package fs

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite"
)

// Path is a Starlark value representing a filesystem path, inspired by Python's pathlib.Path.
// It implements starlark.Value, starlark.HasAttrs, and starlark.HasBinary.
type Path struct {
	path   string
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value     = (*Path)(nil)
	_ starlark.HasAttrs  = (*Path)(nil)
	_ starlark.HasBinary = (*Path)(nil)
)

func (p *Path) String() string        { return fmt.Sprintf("path(%q)", p.path) }
func (p *Path) Type() string          { return "fs.path" }
func (p *Path) Freeze()               {} // immutable
func (p *Path) Truth() starlark.Bool  { return starlark.Bool(p.path != "") }
func (p *Path) Hash() (uint32, error) { return starlark.String(p.path).Hash() }

func (p *Path) newPath(s string) *Path {
	return &Path{path: s, config: p.config}
}

// Binary implements starlark.HasBinary for the `/` operator.
func (p *Path) Binary(op syntax.Token, y starlark.Value, side starlark.Side) (starlark.Value, error) {
	if op == syntax.SLASH && side == starlark.Left {
		if s, ok := starlark.AsString(y); ok {
			return p.newPath(filepath.Join(p.path, s)), nil
		}
		if other, ok := y.(*Path); ok {
			return p.newPath(filepath.Join(p.path, other.path)), nil
		}
	}
	return nil, nil
}

// Attr implements starlark.HasAttrs.
func (p *Path) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("fs.path", name, p.methodBuiltin); handled {
		return v, err
	}

	// Properties
	switch name {
	case "name":
		return starlark.String(filepath.Base(p.path)), nil
	case "parent":
		return p.newPath(filepath.Dir(p.path)), nil
	case "stem":
		return starlark.String(stem(p.path)), nil
	case "suffix":
		return starlark.String(filepath.Ext(p.path)), nil
	case "string":
		return starlark.String(p.path), nil
	case "parts":
		return pathParts(p.path), nil
	}

	// Methods
	if method := p.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

// AttrNames implements starlark.HasAttrs.
func (p *Path) AttrNames() []string {
	propsAndNonIO := []string{
		"name", "parent", "stem", "suffix", "string", "parts",
		"join", "with_name", "with_suffix", "resolve", "clean",
		"is_absolute", "is_relative_to", "relative_to",
		"match", "expanduser",
	}
	ioMethods := []string{
		"exists", "is_file", "is_dir", "is_symlink",
		"stat", "owner", "group",
		"read_text", "read_bytes", "get_reader", "write_to",
		"write_text", "write_bytes", "append_text", "append_bytes", "get_writer", "read_from", "append_from",
		"touch", "mkdir", "remove", "rename",
		"copy_to", "move_to", "truncate",
		"chmod", "chown", "symlink_to", "readlink", "hardlink_to",
		"listdir", "glob", "walk", "disk_usage",
	}
	return libkite.AttrNamesWithTry(propsAndNonIO, ioMethods)
}

func (p *Path) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	// Path manipulation (no I/O)
	case "join":
		return starlark.NewBuiltin("fs.path.join", p.joinMethod)
	case "with_name":
		return starlark.NewBuiltin("fs.path.with_name", p.withNameMethod)
	case "with_suffix":
		return starlark.NewBuiltin("fs.path.with_suffix", p.withSuffixMethod)
	case "resolve":
		return starlark.NewBuiltin("fs.path.resolve", p.resolveMethod)
	case "is_absolute":
		return starlark.NewBuiltin("fs.path.is_absolute", p.isAbsoluteMethod)
	case "is_relative_to":
		return starlark.NewBuiltin("fs.path.is_relative_to", p.isRelativeToMethod)
	case "relative_to":
		return starlark.NewBuiltin("fs.path.relative_to", p.relativeToMethod)
	case "match":
		return starlark.NewBuiltin("fs.path.match", p.matchMethod)
	case "expanduser":
		return starlark.NewBuiltin("fs.path.expanduser", p.expanduserMethod)
	case "clean":
		return starlark.NewBuiltin("fs.path.clean", p.cleanMethod)
	// Type checks & metadata
	case "exists":
		return starlark.NewBuiltin("fs.path.exists", p.existsMethod)
	case "is_file":
		return starlark.NewBuiltin("fs.path.is_file", p.isFileMethod)
	case "is_dir":
		return starlark.NewBuiltin("fs.path.is_dir", p.isDirMethod)
	case "is_symlink":
		return starlark.NewBuiltin("fs.path.is_symlink", p.isSymlinkMethod)
	case "stat":
		return starlark.NewBuiltin("fs.path.stat", p.statMethod)
	case "owner":
		return starlark.NewBuiltin("fs.path.owner", p.ownerMethod)
	case "group":
		return starlark.NewBuiltin("fs.path.group", p.groupMethod)
	// Read
	case "read_text":
		return starlark.NewBuiltin("fs.path.read_text", p.readTextMethod)
	case "read_bytes":
		return starlark.NewBuiltin("fs.path.read_bytes", p.readBytesMethod)
	case "get_reader":
		return starlark.NewBuiltin("fs.path.get_reader", p.getReaderMethod)
	case "write_to":
		return starlark.NewBuiltin("fs.path.write_to", p.writeToMethod)
	// Write
	case "write_text":
		return starlark.NewBuiltin("fs.path.write_text", p.writeTextMethod)
	case "write_bytes":
		return starlark.NewBuiltin("fs.path.write_bytes", p.writeBytesMethod)
	case "append_text":
		return starlark.NewBuiltin("fs.path.append_text", p.appendTextMethod)
	case "append_bytes":
		return starlark.NewBuiltin("fs.path.append_bytes", p.appendBytesMethod)
	case "get_writer":
		return starlark.NewBuiltin("fs.path.get_writer", p.getWriterMethod)
	case "read_from":
		return starlark.NewBuiltin("fs.path.read_from", p.readFromMethod)
	case "append_from":
		return starlark.NewBuiltin("fs.path.append_from", p.appendFromMethod)
	// File & directory ops
	case "touch":
		return starlark.NewBuiltin("fs.path.touch", p.touchMethod)
	case "mkdir":
		return starlark.NewBuiltin("fs.path.mkdir", p.mkdirMethod)
	case "remove":
		return starlark.NewBuiltin("fs.path.remove", p.removeMethod)
	case "rename":
		return starlark.NewBuiltin("fs.path.rename", p.renameMethod)
	case "chmod":
		return starlark.NewBuiltin("fs.path.chmod", p.chmodMethod)
	case "symlink_to":
		return starlark.NewBuiltin("fs.path.symlink_to", p.symlinkToMethod)
	case "copy_to":
		return starlark.NewBuiltin("fs.path.copy_to", p.copyToMethod)
	case "move_to":
		return starlark.NewBuiltin("fs.path.move_to", p.moveToMethod)
	case "truncate":
		return starlark.NewBuiltin("fs.path.truncate", p.truncateMethod)
	case "chown":
		return starlark.NewBuiltin("fs.path.chown", p.chownMethod)
	case "readlink":
		return starlark.NewBuiltin("fs.path.readlink", p.readlinkMethod)
	case "hardlink_to":
		return starlark.NewBuiltin("fs.path.hardlink_to", p.hardlinkToMethod)
	case "listdir":
		return starlark.NewBuiltin("fs.path.listdir", p.listdirMethod)
	case "glob":
		return starlark.NewBuiltin("fs.path.glob", p.globMethod)
	case "walk":
		return starlark.NewBuiltin("fs.path.walk", p.walkMethod)
	case "disk_usage":
		return starlark.NewBuiltin("fs.path.disk_usage", p.diskUsageMethod)
	}
	return nil
}

// stem returns the filename without extension.
// For dotfiles like ".hidden", the whole name is the stem (no extension).
func stem(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	if ext == "" || ext == base {
		return base
	}
	return base[:len(base)-len(ext)]
}

// pathParts splits a path into its components.
func pathParts(path string) *starlark.List {
	if path == "" {
		return starlark.NewList(nil)
	}
	cleaned := filepath.Clean(path)
	var parts []string
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "\\") {
		if vol := filepath.VolumeName(cleaned); vol != "" {
			parts = append(parts, vol+"\\")
			cleaned = cleaned[len(vol)+1:]
		} else {
			parts = append(parts, "/")
			cleaned = strings.TrimPrefix(strings.TrimPrefix(cleaned, "/"), "\\")
		}
	}
	if cleaned != "" && cleaned != "." {
		for _, part := range strings.FieldsFunc(cleaned, func(r rune) bool {
			return r == '/' || r == '\\'
		}) {
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	elems := make([]starlark.Value, len(parts))
	for i, part := range parts {
		elems[i] = starlark.String(part)
	}
	return starlark.NewList(elems)
}

func (p *Path) isDryRun() bool {
	return p.config != nil && p.config.DryRun
}

func (p *Path) joinMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, p.path)
	for _, arg := range args {
		s, ok := starlark.AsString(arg)
		if !ok {
			return nil, fmt.Errorf("fs.path.join: expected string arguments, got %s", arg.Type())
		}
		parts = append(parts, s)
	}
	return p.newPath(filepath.Join(parts...)), nil
}

func (p *Path) withNameMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Name string `name:"name" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	return p.newPath(filepath.Join(filepath.Dir(p.path), params.Name)), nil
}

func (p *Path) withSuffixMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Suffix string `name:"suffix" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	base := filepath.Base(p.path)
	ext := filepath.Ext(base)
	newBase := base[:len(base)-len(ext)] + params.Suffix
	return p.newPath(filepath.Join(filepath.Dir(p.path), newBase)), nil
}

func (p *Path) resolveMethod(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	absPath, err := filepath.Abs(p.path)
	if err != nil {
		return nil, err
	}
	return p.newPath(filepath.Clean(absPath)), nil
}

func (p *Path) cleanMethod(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	return p.newPath(filepath.Clean(p.path)), nil
}

func (p *Path) isAbsoluteMethod(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	return starlark.Bool(filepath.IsAbs(p.path) || strings.HasPrefix(p.path, "/") || strings.HasPrefix(p.path, "\\") || filepath.VolumeName(p.path) != ""), nil
}

func (p *Path) isRelativeToMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Other string `name:"other" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(params.Other, p.path)
	if err != nil {
		return starlark.False, nil
	}
	return starlark.Bool(!strings.HasPrefix(rel, "..")), nil
}

func (p *Path) relativeToMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Other string `name:"other" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(params.Other, p.path)
	if err != nil {
		return nil, fmt.Errorf("fs.path.relative_to: %w", err)
	}
	if strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("fs.path.relative_to: %q is not relative to %q", p.path, params.Other)
	}
	return p.newPath(rel), nil
}

func (p *Path) matchMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Pattern string `name:"pattern" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	matched, err := filepath.Match(params.Pattern, filepath.Base(p.path))
	if err != nil {
		return nil, err
	}
	return starlark.Bool(matched), nil
}

func (p *Path) expanduserMethod(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if !strings.HasPrefix(p.path, "~") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("fs.path.expanduser: %w", err)
	}
	if p.path == "~" {
		return p.newPath(home), nil
	}
	if strings.HasPrefix(p.path, "~/") {
		return p.newPath(filepath.Join(home, p.path[2:])), nil
	}
	// ~user form
	parts := strings.SplitN(p.path[1:], "/", 2)
	u, err := user.Lookup(parts[0])
	if err != nil {
		return nil, fmt.Errorf("fs.path.expanduser: %w", err)
	}
	if len(parts) == 1 {
		return p.newPath(u.HomeDir), nil
	}
	return p.newPath(filepath.Join(u.HomeDir, parts[1])), nil
}
