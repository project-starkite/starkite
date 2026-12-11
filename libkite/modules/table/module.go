// Package table provides table formatting functions for starkite.
package table

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

const ModuleName libkite.ModuleName = "table"

// Module implements table formatting functions.
type Module struct {
	once   sync.Once
	module starlark.Value
	config *libkite.ModuleConfig
}

func New() *Module { return &Module{} }

func (m *Module) Name() libkite.ModuleName { return ModuleName }

func (m *Module) Description() string {
	return "table provides table formatting: new, print"
}

func (m *Module) Load(config *libkite.ModuleConfig) (starlark.StringDict, error) {
	m.once.Do(func() {
		m.config = config
		m.module = libkite.NewTryModule(
			string(ModuleName),
			starlark.StringDict{
				"new":   starlark.NewBuiltin("table.new", m.newTable),
				"print": starlark.NewBuiltin("table.print", m.printTable),
			},
		)
	})
	return starlark.StringDict{string(ModuleName): m.module}, nil
}

func (m *Module) Aliases() starlark.StringDict { return nil }
func (m *Module) FactoryMethod() string        { return "" }

// ExportedTypes implements libkite.TypedModule.
func (m *Module) ExportedTypes() []libkite.TypeDescriptor {
	return []libkite.TypeDescriptor{
		{
			Name:  "table.table",
			Doc:   "Mutable ASCII table builder supporting row insertion and formatted rendering.",
			Value: &TableValue{},
		},
	}
}

// TableValue represents a table with headers and rows
type TableValue struct {
	headers []string
	rows    [][]string
	widths  []int
	frozen  atomic.Bool
}

func (t *TableValue) String() string {
	return fmt.Sprintf("<table %d cols, %d rows>", len(t.headers), len(t.rows))
}
func (t *TableValue) Type() string          { return "table" }
func (t *TableValue) Freeze()               { t.frozen.Store(true) }
func (t *TableValue) Truth() starlark.Bool  { return starlark.Bool(len(t.rows) > 0) }
func (t *TableValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: table") }

func (t *TableValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "add_row":
		return starlark.NewBuiltin("table.add_row", t.addRow), nil
	case "try_add_row":
		return libkite.TryWrap("table.try_add_row", starlark.NewBuiltin("table.add_row", t.addRow)), nil
	case "render":
		return starlark.NewBuiltin("table.render", t.render), nil
	case "try_render":
		return libkite.TryWrap("table.try_render", starlark.NewBuiltin("table.render", t.render)), nil
	case "row_count":
		return starlark.MakeInt(len(t.rows)), nil
	default:
		return nil, nil
	}
}

func (t *TableValue) AttrNames() []string {
	return []string{"add_row", "render", "row_count", "try_add_row", "try_render"}
}

func (t *TableValue) addRow(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if t.frozen.Load() {
		return nil, fmt.Errorf("table.add_row: cannot modify frozen table")
	}
	if len(args) > len(t.headers) {
		return nil, fmt.Errorf("table.add_row: too many values (%d) for table with %d columns", len(args), len(t.headers))
	}
	row := make([]string, len(t.headers))
	for i := range len(t.headers) {
		if i < len(args) {
			s, ok := starlark.AsString(args[i])
			if !ok {
				s = args[i].String()
			}
			row[i] = s
			if len(s) > t.widths[i] {
				t.widths[i] = len(s)
			}
		} else {
			row[i] = ""
		}
	}
	t.rows = append(t.rows, row)
	return starlark.None, nil
}

func (t *TableValue) render(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var sb strings.Builder

	// Header row
	for i, header := range t.headers {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString(padRight(header, t.widths[i]))
	}
	sb.WriteString("\n")

	// Separator
	for i := range t.headers {
		if i > 0 {
			sb.WriteString("-+-")
		}
		sb.WriteString(strings.Repeat("-", t.widths[i]))
	}
	sb.WriteString("\n")

	// Data rows
	for _, row := range t.rows {
		for i, cell := range row {
			if i > 0 {
				sb.WriteString(" | ")
			}
			sb.WriteString(padRight(cell, t.widths[i]))
		}
		sb.WriteString("\n")
	}

	return starlark.String(sb.String()), nil
}

// newTable creates a new table with headers.
// Usage: table.new(["col1", "col2", "col3"])
func (m *Module) newTable(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// newTable requires a *starlark.List which startype can't handle directly
	if len(args) != 1 {
		return nil, fmt.Errorf("new: expected 1 argument (headers), got %d", len(args))
	}
	headerList, ok := args[0].(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("new: argument must be a list, got %s", args[0].Type())
	}

	headers := make([]string, headerList.Len())
	widths := make([]int, headerList.Len())
	for i := range headerList.Len() {
		s, ok := starlark.AsString(headerList.Index(i))
		if !ok {
			return nil, fmt.Errorf("headers must be strings")
		}
		headers[i] = s
		widths[i] = len(s)
	}

	return &TableValue{
		headers: headers,
		rows:    nil,
		widths:  widths,
	}, nil
}

// printTable prints a table to stdout.
// Usage: table.print(tbl)
func (m *Module) printTable(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// printTable requires a *TableValue which startype can't handle
	if len(args) != 1 {
		return nil, fmt.Errorf("print: expected 1 argument (table), got %d", len(args))
	}
	tbl, ok := args[0].(*TableValue)
	if !ok {
		return nil, fmt.Errorf("print: argument must be a table, got %s", args[0].Type())
	}

	rendered, err := tbl.render(thread, fn, nil, nil)
	if err != nil {
		return nil, err
	}

	text := string(rendered.(starlark.String))
	if thread != nil && thread.Print != nil {
		thread.Print(thread, strings.TrimSuffix(text, "\n"))
	} else {
		fmt.Print(text)
	}
	return starlark.None, nil
}

func padRight(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}
