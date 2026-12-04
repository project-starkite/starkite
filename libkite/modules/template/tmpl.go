package template

import (
	"bytes"
	"fmt"
	"sync"
	"text/template"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

const maxTemplateCacheEntries = 512

type templateCacheKey struct {
	source     string
	leftDelim  string
	rightDelim string
}

var (
	templateCacheMu sync.RWMutex
	templateCache   = make(map[templateCacheKey]*template.Template)
)

// getOrParseTemplate retrieves a cached *template.Template or parses and caches a new one.
func getOrParseTemplate(source, leftDelim, rightDelim string) (*template.Template, error) {
	key := templateCacheKey{
		source:     source,
		leftDelim:  leftDelim,
		rightDelim: rightDelim,
	}

	templateCacheMu.RLock()
	if cached, ok := templateCache[key]; ok {
		templateCacheMu.RUnlock()
		return cached, nil
	}
	templateCacheMu.RUnlock()

	t := template.New("tmpl")
	if leftDelim != "" && rightDelim != "" {
		t = t.Delims(leftDelim, rightDelim)
	}
	parsed, err := t.Parse(source)
	if err != nil {
		return nil, err
	}

	templateCacheMu.Lock()
	if len(templateCache) >= maxTemplateCacheEntries {
		clear(templateCache)
	}
	templateCache[key] = parsed
	templateCacheMu.Unlock()

	return parsed, nil
}

// Template is a Starlark value wrapping a parsed Go text/template.
type Template struct {
	source string
	tmpl   *template.Template
	config *libkite.ModuleConfig
}

var (
	_ starlark.Value    = (*Template)(nil)
	_ starlark.HasAttrs = (*Template)(nil)
)

func (t *Template) String() string        { return fmt.Sprintf("template(%q)", truncate(t.source, 40)) }
func (t *Template) Type() string          { return "template" }
func (t *Template) Freeze()               {} // immutable
func (t *Template) Truth() starlark.Bool  { return starlark.Bool(t.source != "") }
func (t *Template) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: template") }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Attr implements starlark.HasAttrs.
func (t *Template) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("template", name, t.methodBuiltin); handled {
		return v, err
	}

	// Properties
	if name == "source" {
		return starlark.String(t.source), nil
	}

	// Methods
	if method := t.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (t *Template) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "render":
		return starlark.NewBuiltin("template.render", t.renderMethod)
	}
	return nil
}

// AttrNames implements starlark.HasAttrs.
func (t *Template) AttrNames() []string {
	return []string{"render", "source", "try_render"}
}

// renderMethod executes the template with the given data.
// Usage: t.render(data, missing_key="default")
func (t *Template) renderMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("template.render: takes exactly 1 argument (data)")
	}

	// Parse kwargs
	missingKey := ""
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "missing_key":
			if kv[1] == starlark.None {
				continue
			}
			s, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("template.render: missing_key must be a string, got %s", kv[1].Type())
			}
			missingKey = s
		default:
			return nil, fmt.Errorf("template.render: unexpected keyword argument %q", key)
		}
	}

	// Apply missing_key option
	tmpl := t.tmpl
	if missingKey != "" {
		switch missingKey {
		case "error", "zero", "default":
			// Clone the template to avoid mutating the original
			var err error
			tmpl, err = t.tmpl.Clone()
			if err != nil {
				return nil, fmt.Errorf("template.render: %w", err)
			}
			tmpl = tmpl.Option("missingkey=" + missingKey)
		default:
			return nil, fmt.Errorf("template.render: missing_key must be \"error\", \"zero\", or \"default\", got %q", missingKey)
		}
	}

	// Convert data to Go value
	expanded, err := libkite.ExpandStructs(args[0])
	if err != nil {
		return nil, fmt.Errorf("template.render: %w", err)
	}
	var goData any
	if err := startype.Starlark(expanded).Go(&goData); err != nil {
		return nil, fmt.Errorf("template.render: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, goData); err != nil {
		return nil, fmt.Errorf("template.render: %w", err)
	}
	return starlark.String(buf.String()), nil
}

// parseTemplate creates a Template from source text with optional delimiters.
func parseTemplate(source, leftDelim, rightDelim string, config *libkite.ModuleConfig) (*Template, error) {
	parsed, err := getOrParseTemplate(source, leftDelim, rightDelim)
	if err != nil {
		return nil, err
	}
	return &Template{
		source: source,
		tmpl:   parsed,
		config: config,
	}, nil
}

// extractDelims extracts the delims kwarg from kwargs.
// Returns left, right delimiter strings (empty if not specified).
func extractDelims(kwargs []starlark.Tuple) (string, string, error) {
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		if key == "delims" {
			tuple, ok := kv[1].(starlark.Tuple)
			if !ok || tuple.Len() != 2 {
				return "", "", fmt.Errorf("delims must be a tuple of (left, right), e.g. (\"<%%\", \"%%>\")")
			}
			left, ok1 := starlark.AsString(tuple[0])
			right, ok2 := starlark.AsString(tuple[1])
			if !ok1 || !ok2 {
				return "", "", fmt.Errorf("delims must be a tuple of two strings")
			}
			return left, right, nil
		}
	}
	return "", "", nil
}
