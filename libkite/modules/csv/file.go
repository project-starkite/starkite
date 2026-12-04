package csv

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

func parseSingleRune(s, caller, field string) (rune, error) {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && size <= 1 {
		return 0, fmt.Errorf("%s: %s contains invalid UTF-8", caller, field)
	}
	if size != len(s) {
		return 0, fmt.Errorf("%s: %s must be a single character, got %q", caller, field, s)
	}
	return r, nil
}

// CsvFile is a Starlark value representing a file path for CSV reading.
type CsvFile struct {
	path   string
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value    = (*CsvFile)(nil)
	_ starlark.HasAttrs = (*CsvFile)(nil)
)

func (f *CsvFile) String() string        { return fmt.Sprintf("csv.file(%q)", f.path) }
func (f *CsvFile) Type() string          { return "csv.file" }
func (f *CsvFile) Freeze()               {}
func (f *CsvFile) Truth() starlark.Bool  { return starlark.Bool(f.path != "") }
func (f *CsvFile) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: csv.file") }

func (f *CsvFile) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("csv.file", name, f.methodBuiltin); handled {
		return v, err
	}

	if name == "path" {
		return starlark.String(f.path), nil
	}

	if method := f.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (f *CsvFile) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "read":
		return starlark.NewBuiltin("csv.file.read", f.readMethod)
	}
	return nil
}

func (f *CsvFile) AttrNames() []string {
	return []string{"path", "read", "try_read"}
}

func (f *CsvFile) isDryRun() bool {
	return f.config != nil && f.config.DryRun
}

// readMethod streams and parses the CSV file.
// Usage: csv.file(path).read(sep=",", comment="", skip=0, header=false)
func (f *CsvFile) readMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Sep     string `name:"sep"`
		Comment string `name:"comment"`
		Skip    int    `name:"skip"`
		Header  bool   `name:"header"`
	}
	p.Sep = ","
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "fs", "read", "read_file", f.path); err != nil {
		return nil, err
	}

	if f.isDryRun() {
		return starlark.NewList(nil), nil
	}

	file, err := os.Open(f.path)
	if err != nil {
		return nil, fmt.Errorf("csv.file.read: %w", err)
	}
	defer file.Close()

	reader := csv.NewReader(file)
	if p.Sep != "" {
		r, err := parseSingleRune(p.Sep, "csv.file.read", "sep")
		if err != nil {
			return nil, err
		}
		reader.Comma = r
	}
	if p.Comment != "" {
		r, err := parseSingleRune(p.Comment, "csv.file.read", "comment")
		if err != nil {
			return nil, err
		}
		reader.Comment = r
	}
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	// Skip rows if requested without allocating record slices or Starlark values.
	for range p.Skip {
		_, err := reader.Read()
		if err == io.EOF {
			return starlark.NewList(nil), nil
		}
		if err != nil {
			return nil, fmt.Errorf("csv.file.read: %w", err)
		}
	}

	if p.Header {
		return f.readStreamAsDict(reader)
	}
	return f.readStreamAsList(reader)
}

func (f *CsvFile) readStreamAsList(reader *csv.Reader) (starlark.Value, error) {
	var rows []starlark.Value
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("csv.file.read: %w", err)
		}
		cols := make([]starlark.Value, len(record))
		for j, field := range record {
			cols[j] = starlark.String(field)
		}
		rows = append(rows, starlark.NewList(cols))
	}
	return starlark.NewList(rows), nil
}

func (f *CsvFile) readStreamAsDict(reader *csv.Reader) (starlark.Value, error) {
	headerRecord, err := reader.Read()
	if err == io.EOF {
		return starlark.NewList(nil), nil
	}
	if err != nil {
		return nil, fmt.Errorf("csv.file.read: %w", err)
	}

	headerKeys := make([]starlark.String, len(headerRecord))
	for i, h := range headerRecord {
		headerKeys[i] = starlark.String(h)
	}

	var rows []starlark.Value
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("csv.file.read: %w", err)
		}
		dict := starlark.NewDict(len(headerKeys))
		for j, key := range headerKeys {
			value := ""
			if j < len(record) {
				value = record[j]
			}
			dict.SetKey(key, starlark.String(value))
		}
		rows = append(rows, dict)
	}
	return starlark.NewList(rows), nil
}
