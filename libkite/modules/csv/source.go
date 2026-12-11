package csv

import (
	"encoding/csv"
	"fmt"
	"os"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

// Writer is a Starlark value wrapping list data for CSV file writing.
type Writer struct {
	data   *starlark.List
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value    = (*Writer)(nil)
	_ starlark.HasAttrs = (*Writer)(nil)
)

func (w *Writer) String() string {
	if w.data == nil {
		return "csv.writer(0 rows)"
	}
	return fmt.Sprintf("csv.writer(%d rows)", w.data.Len())
}
func (w *Writer) Type() string { return "csv.writer" }
func (w *Writer) Freeze() {
	if w.data != nil {
		w.data.Freeze()
	}
}
func (w *Writer) Truth() starlark.Bool  { return starlark.Bool(w.data != nil && w.data.Len() > 0) }
func (w *Writer) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: csv.writer") }

func (w *Writer) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("csv.writer", name, w.methodBuiltin); handled {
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
		return starlark.NewBuiltin("csv.writer.write_file", w.writeFileMethod)
	}
	return nil
}

func (w *Writer) AttrNames() []string {
	return []string{"data", "try_write_file", "write_file"}
}

func (w *Writer) isDryRun() bool {
	return w.config != nil && w.config.DryRun
}

// writeFileMethod writes CSV data to a file.
// Usage: csv.from(data).write_file(path, sep=",", headers=None)
func (w *Writer) writeFileMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Path string `name:"path" position:"0" required:"true"`
		Sep  string `name:"sep"`
	}
	p.Sep = ","

	// Extract headers kwarg manually since it's a *starlark.List
	var headersList *starlark.List
	filteredKwargs := make([]starlark.Tuple, 0, len(kwargs))
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		if key == "headers" {
			if kv[1] != starlark.None {
				hl, ok := kv[1].(*starlark.List)
				if !ok {
					return nil, fmt.Errorf("csv.writer.write_file: headers must be a list or None, got %s", kv[1].Type())
				}
				headersList = hl
			}
		} else {
			filteredKwargs = append(filteredKwargs, kv)
		}
	}

	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	comma := ','
	if p.Sep != "" {
		var err error
		comma, err = parseSingleRune(p.Sep, "csv.writer.write_file", "sep")
		if err != nil {
			return nil, err
		}
	}

	if err := libkite.Check(thread, "fs", "write", "write", p.Path); err != nil {
		return nil, err
	}

	if w.isDryRun() {
		return starlark.None, nil
	}

	if w.data.Len() == 0 {
		if err := os.WriteFile(p.Path, []byte(""), 0644); err != nil {
			return nil, fmt.Errorf("csv.writer.write_file: %w", err)
		}
		return starlark.None, nil
	}

	// Auto-detect: dict/struct rows or list rows
	firstElem := w.data.Index(0)
	if _, ok, err := libkite.ValueToDict(firstElem); err != nil {
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	} else if ok {
		return w.writeDictRows(p.Path, comma, headersList)
	}
	return w.writeListRows(p.Path, comma)
}

func (w *Writer) writeListRows(path string, comma rune) (starlark.Value, error) {
	outFile, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}

	writer := csv.NewWriter(outFile)
	writer.Comma = comma

	iter := w.data.Iterate()
	defer iter.Done()
	var row starlark.Value
	var record []string
	for iter.Next(&row) {
		rowList, ok := row.(*starlark.List)
		if !ok {
			outFile.Close()
			os.Remove(path)
			return nil, fmt.Errorf("csv.writer.write_file: expected list of lists, got %s", row.Type())
		}
		n := rowList.Len()
		if cap(record) < n {
			record = make([]string, n)
		} else {
			record = record[:n]
		}
		for i := range n {
			record[i] = stringValue(rowList.Index(i))
		}
		if err := writer.Write(record); err != nil {
			outFile.Close()
			os.Remove(path)
			return nil, fmt.Errorf("csv.writer.write_file: %w", err)
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		outFile.Close()
		os.Remove(path)
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}
	return starlark.None, nil
}

func (w *Writer) writeDictRows(path string, comma rune, headersList *starlark.List) (starlark.Value, error) {
	// Determine headers
	var headers []string
	if headersList != nil {
		headers = make([]string, headersList.Len())
		for i := range headersList.Len() {
			headers[i] = stringValue(headersList.Index(i))
		}
	}

	// If no headers provided, extract from first dict or struct
	if len(headers) == 0 {
		firstDict, ok, err := libkite.ValueToDict(w.data.Index(0))
		if err != nil {
			return nil, fmt.Errorf("csv.writer.write_file: %w", err)
		}
		if !ok {
			return nil, fmt.Errorf("csv.writer.write_file: expected dict or struct, got %s", w.data.Index(0).Type())
		}
		for _, item := range firstDict.Items() {
			headers = append(headers, stringValue(item[0]))
		}
	}

	headerKeys := make([]starlark.String, len(headers))
	for i, h := range headers {
		headerKeys[i] = starlark.String(h)
	}

	outFile, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}

	writer := csv.NewWriter(outFile)
	writer.Comma = comma

	// Write header row
	if err := writer.Write(headers); err != nil {
		outFile.Close()
		os.Remove(path)
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}

	// Write data rows
	iter := w.data.Iterate()
	defer iter.Done()
	var record starlark.Value
	row := make([]string, len(headerKeys))
	for iter.Next(&record) {
		dict, ok, err := libkite.ValueToDict(record)
		if err != nil || !ok {
			outFile.Close()
			os.Remove(path)
			if err != nil {
				return nil, fmt.Errorf("csv.writer.write_file: %w", err)
			}
			return nil, fmt.Errorf("csv.writer.write_file: expected dict or struct, got %s", record.Type())
		}
		for i, key := range headerKeys {
			if val, found, _ := dict.Get(key); found {
				row[i] = stringValue(val)
			} else {
				row[i] = ""
			}
		}
		if err := writer.Write(row); err != nil {
			outFile.Close()
			os.Remove(path)
			return nil, fmt.Errorf("csv.writer.write_file: %w", err)
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		outFile.Close()
		os.Remove(path)
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return nil, fmt.Errorf("csv.writer.write_file: %w", err)
	}
	return starlark.None, nil
}
