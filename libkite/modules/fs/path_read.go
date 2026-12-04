package fs

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

func (p *Path) existsMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "exists", checkPath(p.path)); err != nil {
		return nil, err
	}
	_, err := os.Stat(p.path)
	return starlark.Bool(err == nil), nil
}

func (p *Path) isFileMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "is_file", checkPath(p.path)); err != nil {
		return nil, err
	}
	info, err := os.Stat(p.path)
	if err != nil {
		return starlark.False, nil
	}
	return starlark.Bool(info.Mode().IsRegular()), nil
}

func (p *Path) isDirMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "is_dir", checkPath(p.path)); err != nil {
		return nil, err
	}
	info, err := os.Stat(p.path)
	if err != nil {
		return starlark.False, nil
	}
	return starlark.Bool(info.IsDir()), nil
}

func (p *Path) isSymlinkMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "is_symlink", checkPath(p.path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(p.path)
	if err != nil {
		return starlark.False, nil
	}
	return starlark.Bool(info.Mode()&fs.ModeSymlink != 0), nil
}

func (p *Path) statMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "file_stat", checkPath(p.path)); err != nil {
		return nil, err
	}
	info, err := os.Stat(p.path)
	if err != nil {
		return nil, err
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"name":     starlark.String(info.Name()),
		"size":     starlark.MakeInt64(info.Size()),
		"mode":     starlark.String(info.Mode().String()),
		"is_dir":   starlark.Bool(info.IsDir()),
		"mod_time": starlark.String(info.ModTime().Format(time.RFC3339)),
	}), nil
}

func (p *Path) readTextMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "read_file", checkPath(p.path)); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p.path)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "read", p.path, err)
	}
	return starlark.String(data), nil
}

func (p *Path) readBytesMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "read_bytes", checkPath(p.path)); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p.path)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "read", p.path, err)
	}
	return starlark.Bytes(data), nil
}

func (p *Path) listdirMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "listdir", checkPath(p.path)); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p.path)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "read", p.path, err)
	}
	elems := make([]starlark.Value, 0, len(entries))
	for _, entry := range entries {
		childPath := filepath.Join(p.path, entry.Name())
		if err := libkite.Check(thread, "fs", "read", "listdir", checkPath(childPath)); err != nil {
			continue
		}
		elems = append(elems, p.newPath(childPath))
	}
	return starlark.NewList(elems), nil
}

func (p *Path) globMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Pattern string `name:"pattern" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	fullPattern := filepath.Join(p.path, params.Pattern)
	if err := libkite.Check(thread, "fs", "read", "glob", checkPath(fullPattern)); err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(fullPattern)
	if err != nil {
		return nil, err
	}
	elems := make([]starlark.Value, 0, len(matches))
	for _, match := range matches {
		if err := libkite.Check(thread, "fs", "read", "glob", checkPath(match)); err != nil {
			continue
		}
		elems = append(elems, p.newPath(match))
	}
	return starlark.NewList(elems), nil
}

func (p *Path) readlinkMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "readlink", checkPath(p.path)); err != nil {
		return nil, err
	}
	target, err := os.Readlink(p.path)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "read", p.path, err)
	}
	return p.newPath(target), nil
}

func (p *Path) walkMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "walk", checkPath(p.path)); err != nil {
		return nil, err
	}
	var results []starlark.Value
	err := filepath.WalkDir(p.path, func(walkPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if walkPath != p.path {
			if permErr := libkite.Check(thread, "fs", "read", "walk", checkPath(walkPath)); permErr != nil {
				return filepath.SkipDir
			}
		}
		entries, err := os.ReadDir(walkPath)
		if err != nil {
			return err
		}
		var dirs, files []starlark.Value
		for _, entry := range entries {
			childPath := filepath.Join(walkPath, entry.Name())
			if permErr := libkite.Check(thread, "fs", "read", "walk", checkPath(childPath)); permErr != nil {
				continue
			}
			if entry.IsDir() {
				dirs = append(dirs, starlark.String(entry.Name()))
			} else {
				files = append(files, starlark.String(entry.Name()))
			}
		}
		tuple := starlark.Tuple{
			p.newPath(walkPath),
			starlark.NewList(dirs),
			starlark.NewList(files),
		}
		results = append(results, tuple)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return starlark.NewList(results), nil
}

func (p *Path) diskUsageMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "read", "disk_usage", checkPath(p.path)); err != nil {
		return nil, err
	}
	return diskUsageInfo(p.path)
}
