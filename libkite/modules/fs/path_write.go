package fs

import (
	"fmt"
	"io/fs"
	"os"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

func (p *Path) writeTextMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Content string `name:"content" position:"0" required:"true"`
		Mode    int    `name:"mode"`
	}
	params.Mode = 0644
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "write", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.WriteFile(p.path, []byte(params.Content), fs.FileMode(params.Mode)); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) writeBytesMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Content starlark.Value `name:"content" position:"0" required:"true"`
		Mode    int            `name:"mode"`
	}
	params.Mode = 0644
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	var data []byte
	switch v := params.Content.(type) {
	case starlark.Bytes:
		data = []byte(string(v))
	case starlark.String:
		data = []byte(string(v))
	default:
		return nil, fmt.Errorf("fs.path.write_bytes: content must be bytes or string, got %s", params.Content.Type())
	}
	if err := libkite.Check(thread, "fs", "write", "write", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	if err := os.WriteFile(p.path, data, fs.FileMode(params.Mode)); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) appendTextMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Content string `name:"content" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "write", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	f, err := os.OpenFile(p.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(params.Content); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}

func (p *Path) appendBytesMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var params struct {
		Content starlark.Value `name:"content" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&params); err != nil {
		return nil, err
	}
	var data []byte
	switch v := params.Content.(type) {
	case starlark.Bytes:
		data = []byte(string(v))
	case starlark.String:
		data = []byte(string(v))
	default:
		return nil, fmt.Errorf("fs.path.append_bytes: content must be bytes or string, got %s", params.Content.Type())
	}
	if err := libkite.Check(thread, "fs", "write", "write", checkPath(p.path)); err != nil {
		return nil, err
	}
	if p.isDryRun() {
		return starlark.None, nil
	}
	f, err := os.OpenFile(p.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return nil, libkite.WrapOSPermissionError("fs", "write", p.path, err)
	}
	return starlark.None, nil
}
