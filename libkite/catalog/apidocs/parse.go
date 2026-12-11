// Package apidocs turns Starkite's API reference documents into signature and
// prose entries the language server and documentation engines can attach.
//
// The reference documents under docs/references/api are written as markdown
// tables in a consistent shape:
//
//	| `fs.path(path)`   | `Path`   | Create a Path from a string |
//	| `p.read_text()`   | `string` | Read file as text           |
//
// The first cell is a call or property, the second its type, the third its
// description. That is the only source in the repository that carries
// parameter names, because a Starlark builtin does not record its own arity.
// The runtime registry supplies the authoritative set of names; these entries
// supply what the names mean.
package apidocs

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Entry is one documented call or property.
type Entry struct {
	// Module is the reference file the entry came from, without extension —
	// "fs", "http", "k8s".
	Module string

	// Receiver is the text left of the dot in the first cell. It is the
	// module name for a module-level function ("fs" in `fs.path(...)`), a
	// short variable for an object method ("p" in `p.read_text()`), or empty
	// for a bare global.
	Receiver string

	// Name is the member name — "path", "read_text".
	Name string

	// Signature is the full first cell — "fs.path(path)".
	Signature string

	// Params are the parameter names parsed out of the signature.
	Params []string

	// Returns is the second cell — "Path", "string".
	Returns string

	// Doc is the third cell.
	Doc string

	// IsProperty is true when the first cell carries no parentheses, which
	// marks a property table rather than a method table.
	IsProperty bool
}

// ParseDir reads every markdown file in dir and returns the entries it finds.
func ParseDir(dir string) ([]Entry, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)

	var all []Entry
	for _, path := range matches {
		module := strings.TrimSuffix(filepath.Base(path), ".md")
		if module == "index" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		entries, err := parseFile(module, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		all = append(all, entries...)
	}
	return all, nil
}

// columns records what each cell of the current table means.
type columns struct {
	returns int    // index of the type/returns column, -1 when absent
	doc     int    // index of the description column, -1 when absent
	subject string // the first column's own header: "method", "property", …
}

func (c columns) valid() bool { return c.returns >= 0 || c.doc >= 0 }

type tableState uint8

const (
	tableNone tableState = iota
	tableAPI
	tableSkip
)

// isAPISubjectHeader limits parsing to API member tables so prose tables
// (Parameter, Kwarg, Category, Flag, Preset, Operation, etc.) are skipped cleanly.
func isAPISubjectHeader(h string) bool {
	switch h {
	case "function", "functions",
		"method", "methods",
		"property", "properties",
		"attribute", "attributes",
		"member", "members",
		"factory", "factories",
		"constructor", "constructors",
		"method / property", "attribute / method",
		"constant", "constants",
		"symbol", "symbols",
		"global", "globals",
		"builtin", "builtins",
		"call", "calls":
		return true
	default:
		return false
	}
}

// readHeader interprets a table header row.
func readHeader(cells []string) (columns, bool) {
	if len(cells) < 2 {
		return columns{}, false
	}
	cols := columns{returns: -1, doc: -1}
	for i, cell := range cells {
		h := strings.ToLower(strings.TrimSpace(cell))
		switch {
		case i == 0:
			cols.subject = h
		case cols.returns < 0 && (h == "type" || h == "returns" || h == "return type"):
			cols.returns = i
		case cols.doc < 0 && (h == "description" || h == "details" || h == "summary"):
			cols.doc = i
		}
	}
	if !isAPISubjectHeader(cols.subject) {
		return columns{}, false
	}
	if cols.doc < 0 && len(cells) >= 3 && cols.returns == 1 {
		cols.doc = 2
	}
	return cols, cols.valid()
}

func parseFile(module string, r io.Reader) ([]Entry, error) {
	s := bufio.NewScanner(r)
	var (
		entries []Entry
		cols    columns
		state   tableState
		inFence bool
	)

	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			state = tableNone
			continue
		}
		if inFence {
			continue
		}
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			state = tableNone
			continue
		}

		cells := splitRow(line)
		if len(cells) == 0 {
			state = tableNone
			continue
		}

		if isSeparatorRow(cells) {
			continue
		}

		switch state {
		case tableSkip:
			continue
		case tableNone:
			if c, ok := readHeader(cells); ok {
				cols = c
				state = tableAPI
			} else {
				state = tableSkip
			}
			continue
		case tableAPI:
			if entry, ok := parseRow(module, cols, cells); ok {
				entries = append(entries, entry)
			}
		}
	}
	return entries, s.Err()
}

func parseRow(module string, cols columns, cells []string) (Entry, bool) {
	if len(cells) == 0 {
		return Entry{}, false
	}
	rawFirst := cleanCell(cells[0])
	if rawFirst == "" {
		return Entry{}, false
	}

	receiver, name, params, isProperty := parseSignature(rawFirst)
	if name == "" || strings.HasPrefix(name, "[") || strings.HasPrefix(name, "\"") || strings.HasPrefix(name, "'") {
		return Entry{}, false
	}

	var returns string
	if cols.returns >= 0 && cols.returns < len(cells) {
		returns = cleanReturns(cells[cols.returns])
	}
	var doc string
	if cols.doc >= 0 && cols.doc < len(cells) {
		doc = strings.TrimSpace(cells[cols.doc])
	}

	return Entry{
		Module:     module,
		Receiver:   receiver,
		Name:       name,
		Signature:  rawFirst,
		Params:     params,
		Returns:    returns,
		Doc:        doc,
		IsProperty: isProperty,
	}, true
}

func parseSignature(raw string) (receiver, name string, params []string, isProperty bool) {
	open := strings.Index(raw, "(")
	close := strings.LastIndex(raw, ")")
	if open < 0 || close < open {
		isProperty = true
		receiver, name = splitMember(raw)
		return receiver, name, nil, isProperty
	}

	receiver, name = splitMember(raw[:open])
	params = splitParams(raw[open+1 : close])
	return receiver, name, params, false
}

func splitMember(head string) (receiver, name string) {
	head = strings.TrimSpace(head)
	dot := strings.LastIndex(head, ".")
	if dot < 0 {
		return "", head
	}
	return head[:dot], head[dot+1:]
}

func splitParams(inside string) []string {
	inside = strings.TrimSpace(inside)
	if inside == "" {
		return nil
	}
	var (
		params  []string
		start   int
		depth   int
		quote   byte
		escaped bool
	)
	for i := 0; i < len(inside); i++ {
		ch := inside[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '[', '(', '{':
			depth++
		case ']', ')', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if p := cleanParam(inside[start:i]); p != "" {
					params = append(params, p)
				}
				start = i + 1
			}
		}
	}
	if p := cleanParam(inside[start:]); p != "" {
		params = append(params, p)
	}
	return params
}

func cleanParam(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, "[]*")
	raw = strings.TrimSpace(raw)
	if eq := strings.Index(raw, "="); eq >= 0 {
		raw = strings.TrimSpace(raw[:eq])
	}
	if colon := strings.Index(raw, ":"); colon >= 0 {
		raw = strings.TrimSpace(raw[:colon])
	}
	return raw
}

func cleanCell(cell string) string {
	cell = strings.TrimSpace(cell)
	cell = strings.TrimPrefix(cell, "`")
	cell = strings.TrimSuffix(cell, "`")
	return strings.TrimSpace(cell)
}

func cleanReturns(cell string) string {
	cell = strings.TrimSpace(strings.ReplaceAll(cell, "`", ""))
	if !strings.Contains(cell, "|") {
		return cell
	}
	rawParts := strings.Split(cell, "|")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " or ")
}

func splitRow(line string) []string {
	inner := strings.TrimPrefix(line, "|")
	if !strings.HasSuffix(inner, "\\|") {
		inner = strings.TrimSuffix(inner, "|")
	}
	var (
		parts  []string
		buf    strings.Builder
		inCode bool
	)
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if ch == '\\' && i+1 < len(inner) && inner[i+1] == '|' {
			buf.WriteByte('|')
			i++
			continue
		}
		if ch == '`' {
			inCode = !inCode
			buf.WriteByte(ch)
			continue
		}
		if ch == '|' && !inCode {
			parts = append(parts, strings.TrimSpace(buf.String()))
			buf.Reset()
			continue
		}
		buf.WriteByte(ch)
	}
	parts = append(parts, strings.TrimSpace(buf.String()))
	return parts
}

func isSeparatorRow(cells []string) bool {
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		cleaned := strings.Trim(c, "-: ")
		if cleaned != "" {
			return false
		}
	}
	return true
}
