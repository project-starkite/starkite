package yaml

import (
	"bytes"
	"fmt"
	"os"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	goyaml "gopkg.in/yaml.v3"

	"github.com/project-starkite/starkite/libkite"
)

// Writer is a Starlark value wrapping data for YAML file writing.
type Writer struct {
	data   starlark.Value
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value    = (*Writer)(nil)
	_ starlark.HasAttrs = (*Writer)(nil)
)

func (w *Writer) String() string {
	if w.data == nil {
		return "yaml.writer(None)"
	}
	return fmt.Sprintf("yaml.writer(%s)", w.data.Type())
}
func (w *Writer) Type() string { return "yaml.writer" }
func (w *Writer) Freeze() {
	if w.data != nil {
		w.data.Freeze()
	}
}
func (w *Writer) Truth() starlark.Bool {
	return starlark.Bool(w.data != nil && w.data != starlark.None)
}
func (w *Writer) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: yaml.writer") }

func (w *Writer) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("yaml.writer", name, w.methodBuiltin); handled {
		return v, err
	}

	if name == "data" {
		if w.data == nil {
			return starlark.None, nil
		}
		return w.data, nil
	}

	if method := w.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (w *Writer) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "write_file":
		return starlark.NewBuiltin("yaml.writer.write_file", w.writeFileMethod)
	}
	return nil
}

func (w *Writer) AttrNames() []string {
	return libkite.AttrNamesWithTry([]string{"data"}, []string{"write_file"})
}

func (w *Writer) isDryRun() bool {
	return w.config != nil && w.config.DryRun
}

// writeFileMethod writes YAML data to a file.
// If data is a list, writes multi-doc with --- separators.
// Otherwise writes a single document.
// Usage: yaml.from(data).write_file(path)
func (w *Writer) writeFileMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("yaml.writer.write_file: expected 1 argument (path), got %d", len(args))
	}
	path, ok := starlark.AsString(args[0])
	if !ok {
		return nil, fmt.Errorf("yaml.writer.write_file: path must be a string, got %s", args[0].Type())
	}

	if err := libkite.Check(thread, "fs", "write", "write", path); err != nil {
		return nil, err
	}

	if w.isDryRun() {
		return starlark.None, nil
	}

	var output []byte

	if list, ok := w.data.(*starlark.List); ok {
		// Multi-doc: iterate list items, marshal each with --- separator
		var buf bytes.Buffer
		for i := range list.Len() {
			if i > 0 {
				buf.WriteString("---\n")
			}
			expanded, err := libkite.ExpandStructs(list.Index(i))
			if err != nil {
				return nil, fmt.Errorf("yaml.writer.write_file[%d]: %w", i, err)
			}
			var goVal any
			if err := startype.Starlark(expanded).Go(&goVal); err != nil {
				return nil, fmt.Errorf("yaml.writer.write_file[%d]: %w", i, err)
			}
			data, err := goyaml.Marshal(goVal)
			if err != nil {
				return nil, fmt.Errorf("yaml.writer.write_file[%d]: %w", i, err)
			}
			buf.Write(data)
		}
		output = buf.Bytes()
	} else {
		// Single doc
		expanded, err := libkite.ExpandStructs(w.data)
		if err != nil {
			return nil, fmt.Errorf("yaml.writer.write_file: %w", err)
		}
		var goVal any
		if err := startype.Starlark(expanded).Go(&goVal); err != nil {
			return nil, fmt.Errorf("yaml.writer.write_file: %w", err)
		}
		output, err = goyaml.Marshal(goVal)
		if err != nil {
			return nil, fmt.Errorf("yaml.writer.write_file: %w", err)
		}
	}

	if err := os.WriteFile(path, output, 0644); err != nil {
		return nil, fmt.Errorf("yaml.writer.write_file: %w", err)
	}
	return starlark.None, nil
}
