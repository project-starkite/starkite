package fs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

func (p *Path) touchMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		ExistOk bool `name:"exist_ok"`
	}
	params.ExistOk = true
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "touch", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	_, err := os.Stat(p.path)
	if errors.Is(err, os.ErrNotExist) {
		f, err := os.Create(p.path)
		if err != nil {
			return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
		}
		f.Close()
		return starlark.None, nil
	}
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	if !params.ExistOk {
		return nil, fmt.Errorf("file already exists: %s", p.path)
	}
	now := time.Now()
	if err := os.Chtimes(p.path, now, now); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) mkdirMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Parents bool `name:"parents"`
		Mode    int  `name:"mode"`
	}
	params.Mode = 0755
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "mkdir", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	var err error
	if params.Parents {
		err = os.MkdirAll(p.path, fs.FileMode(params.Mode))
	} else {
		err = os.Mkdir(p.path, fs.FileMode(params.Mode))
	}
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) removeMethod(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "fs", "delete", "remove", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Remove(p.path); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "delete", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) renameMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Target string `name:"target" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	target := params.Target
	if err := libkite.Check(thread, "fs", "delete", "rename", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "rename", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "rename", checkPath(target)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return p.newPath(target), nil
	}
	if err := os.Rename(p.path, target); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", target, err)
	}
	return p.newPath(target), nil
}

func (p *Path) chmodMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Mode int `name:"mode" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "chmod", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Chmod(p.path, fs.FileMode(params.Mode)); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) symlinkToMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Target string `name:"target" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "symlink", checkPath(p.path)); err != nil {
		return nil, err
	}
	resolvedTarget := params.Target
	if !filepath.IsAbs(resolvedTarget) {
		resolvedTarget = filepath.Join(filepath.Dir(p.path), resolvedTarget)
	}
	if err := libkite.Check(thread, "fs", "read", "symlink", checkPath(resolvedTarget)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Symlink(params.Target, p.path); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) copyToMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Target string `name:"target" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "copy", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "copy", checkPath(params.Target)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return p.newPath(params.Target), nil
	}
	srcFile, err := os.Open(p.path)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "read", p.path, err)
	}
	defer srcFile.Close()
	dstFile, err := os.Create(params.Target)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", params.Target, err)
	}
	defer dstFile.Close()
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", params.Target, err)
	}
	return p.newPath(params.Target), nil
}

func (p *Path) moveToMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Target string `name:"target" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "delete", "move", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "move", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "move", checkPath(params.Target)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return p.newPath(params.Target), nil
	}
	if err := os.Rename(p.path, params.Target); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", params.Target, err)
	}
	return p.newPath(params.Target), nil
}

func (p *Path) truncateMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Size int64 `name:"size" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "truncate", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Truncate(p.path, params.Size); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) chownMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Uid int `name:"uid"`
		Gid int `name:"gid"`
	}
	params.Uid = -1
	params.Gid = -1
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "chown", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Chown(p.path, params.Uid, params.Gid); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) hardlinkToMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Target string `name:"target" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "hardlink", checkPath(p.path)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "hardlink", checkPath(params.Target)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "hardlink", checkPath(params.Target)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.Link(params.Target, p.path); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}
