package catalog

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/catalog/apidocs"
)

var defaultFactoryReturns = map[string]string{
	// Arguments
	"args.parse": "args.result",

	// Encoding & Digests
	"base64.file":  "base64.file",
	"base64.text":  "base64.source",
	"base64.bytes": "base64.source",
	"hash.file":    "hash.file",
	"hash.text":    "hash.source",
	"hash.bytes":   "hash.source",

	// Containers
	"containers.config":      "containers.client",
	"containers.exec":        "containers.exec_result",
	"containers.client.exec": "containers.exec_result",
	"containers.client.logs": "io.reader",

	// Filesystem & Strings
	"fs.path":     "fs.path",
	"strings.cut": "strings.cut_result",

	// Fleet & Inventory
	"fleet.new":          "fleet.fleet",
	"fleet.file":         "fleet.fleet",
	"fleet.hosts_file":   "fleet.fleet",
	"fleet.host_file":    "fleet.fleet",
	"fleet.fleet.filter": "fleet.fleet",
	"inventory.file":     "inventory.inventory",
	"inventory.filter":   "inventory.inventory",
	"inventory.merge":    "inventory.inventory",

	// HTTP
	"http.url":                 "http.url",
	"http.server":              "http.server",
	"http.get":                 "http.response",
	"http.post":                "http.response",
	"http.put":                 "http.response",
	"http.patch":               "http.response",
	"http.delete":              "http.response",
	"http.url.get":             "http.response",
	"http.url.post":            "http.response",
	"http.url.put":             "http.response",
	"http.url.patch":           "http.response",
	"http.url.delete":          "http.response",
	"http.response.get_reader": "io.reader",

	// Logging, Control & Formatting
	"log.logger":           "log.logger",
	"log.logger.attrs":     "log.logger",
	"log.logger.group":     "log.logger",
	"os.try_exec":          "os.exec_result",
	"os.shell":             "os.shell",
	"os.sh":                "os.shell",
	"os.bash":              "os.shell",
	"os.zsh":               "os.shell",
	"os.cmdexe":            "os.shell",
	"os.powershell":        "os.shell",
	"os.shell.try_exec":    "os.exec_result",
	"regexp.compile":       "regexp.pattern",
	"regexp.find":          "regexp.match",
	"regexp.pattern.find":  "regexp.match",
	"retry.do":             "retry.result",
	"retry.with_backoff":   "retry.result",
	"sandbox.config":       "sandbox.sandbox",
	"sandbox.run_script":   "sandbox.exec_result",
	"sandbox.sandbox.exec": "sandbox.exec_result",
	"table.new":            "table.table",
	"template.text":        "template.template",
	"template.file":        "template.template",
	"template.bytes":       "template.template",

	// Time & Duration
	"time.now":      "time.time",
	"time.parse":    "time.time",
	"time.duration": "time.duration",
	"time.since":    "time.duration",
	"time.until":    "time.duration",
	"time.time.utc": "time.time",
	"time.time.add": "time.time",
	"time.time.sub": "time.duration",

	// Structured Data & Archives
	"json.file":   "json.file",
	"json.source": "json.writer",
	"yaml.file":   "yaml.file",
	"yaml.source": "yaml.writer",
	"csv.file":    "csv.file",
	"csv.source":  "csv.writer",
	"zip.file":    "zip.archive",
	"gzip.file":   "gzip.file",
	"gzip.text":   "gzip.source",
	"gzip.bytes":  "gzip.source",

	// AI & MCP
	"mcp.connect":      "mcp.client",
	"mcp.client.tools": "mcp.tools",
	"mcp.client.call":  "mcp.result",

	// Cloud, Database & Remote Ops
	"k8s.config":              "k8s.client",
	"k8s.controller":          "k8s.controller",
	"k8s.webhook":             "k8s.webhook",
	"k8s.finalizer":           "k8s.finalizer",
	"k8s.condition":           "k8s.condition",
	"k8s.port_forward":        "k8s.port_forward",
	"k8s.client.controller":   "k8s.controller",
	"k8s.client.finalizer":    "k8s.finalizer",
	"k8s.client.condition":    "k8s.condition",
	"k8s.client.port_forward": "k8s.port_forward",
	"k8s.client.fleet":        "fleet.fleet",
	"sql.open":                "sql.connection",
	"sql.stmt":                "sql.stmt",
	"sql.connection.begin":    "sql.transaction",
	"ssh.config":              "ssh.client",
	"ssh.client.fleet":        "fleet.fleet",
}

// Catalog represents the unified metadata catalog for a Starkite runtime edition.
type Catalog struct {
	globals        []Symbol
	globalByName   map[string]Symbol
	members        map[string][]Symbol
	memberByName   map[string]map[string]Symbol
	factoryReturns map[string]string
	modules        map[string]string
	docs           *DocIndex
}

// Build constructs a Catalog from a module registry and static API doc tables.
func Build(reg *libkite.Registry) *Catalog {
	c := &Catalog{
		globalByName:   make(map[string]Symbol),
		members:        make(map[string][]Symbol),
		memberByName:   make(map[string]map[string]Symbol),
		factoryReturns: make(map[string]string),
		modules:        make(map[string]string),
		docs:           NewDocIndex(apidocs.Table),
	}

	maps.Copy(c.factoryReturns, defaultFactoryReturns)

	if reg == nil {
		return c
	}

	loaded, _ := reg.LoadAll()
	visiting := make(map[string]bool)

	// Pass 1: Module namespaces, members, and declarative types
	for _, name := range reg.Names() {
		moduleName := string(name)
		description := ""
		m, ok := reg.Get(name)
		if ok {
			description = m.Description()
		}
		c.modules[moduleName] = description
		c.globals = append(c.globals, Symbol{
			Name: moduleName,
			Kind: KindNamespace,
			Doc:  description,
		})

		// Introspect module namespace members
		if value, ok := loaded[moduleName]; ok {
			c.members[moduleName] = c.attrSymbols(value, moduleName, visiting)
		}

		// Introspect declarative types if module implements TypedModule
		if tm, ok := m.(libkite.TypedModule); ok {
			for _, td := range tm.ExportedTypes() {
				if td.Value != nil {
					c.members[td.Name] = c.attrSymbols(td.Value, td.Name, visiting)
				}
				for method, retType := range td.Returns {
					c.factoryReturns[td.Name+"."+method] = retType
				}
			}
		}
	}

	// Pass 2: Global aliases and predeclared identifiers
	seen := make(map[string]bool, len(c.globals))
	for _, g := range c.globals {
		seen[g.Name] = true
	}
	addGlobal := func(name string, value starlark.Value) {
		if seen[name] {
			return
		}
		seen[name] = true
		c.globals = append(c.globals, c.globalSymbol(name, value))
	}
	for name, value := range reg.GetAliases() {
		addGlobal(name, value)
	}
	for name, value := range reg.Predeclared() {
		addGlobal(name, value)
	}
	for name, value := range starlark.Universe {
		addGlobal(name, value)
	}
	for name, value := range libkite.RuntimeGlobalBuiltins() {
		addGlobal(name, value)
	}

	slices.SortFunc(c.globals, func(a, b Symbol) int {
		return cmp.Compare(a.Name, b.Name)
	})
	for _, g := range c.globals {
		c.globalByName[g.Name] = g
	}
	for owner, syms := range c.members {
		byName := make(map[string]Symbol, len(syms))
		for _, sym := range syms {
			byName[sym.Name] = sym
		}
		c.memberByName[owner] = byName
	}
	return c
}

func isBuiltinValue(v starlark.Value) bool {
	switch v.(type) {
	case starlark.String, starlark.Bytes, starlark.Int, starlark.Float, starlark.Bool, starlark.NoneType,
		*starlark.List, *starlark.Dict, starlark.Tuple, *starlark.Set, *starlarkstruct.Struct:
		return true
	default:
		return false
	}
}

func safeAttr(hasAttrs starlark.HasAttrs, name string) (val starlark.Value, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			val = nil
			ok = false
		}
	}()
	v, err := hasAttrs.Attr(name)
	if err != nil || v == nil {
		return nil, false
	}
	return v, true
}

func (c *Catalog) attrSymbols(val starlark.Value, owner string, visiting map[string]bool) []Symbol {
	if visiting[owner] {
		return nil
	}
	visiting[owner] = true
	defer delete(visiting, owner)

	hasAttrs, ok := val.(starlark.HasAttrs)
	if !ok {
		return nil
	}
	attrNames := hasAttrs.AttrNames()
	out := make([]Symbol, 0, len(attrNames))
	seen := make(map[string]bool, len(attrNames))
	isModuleOwner := !strings.Contains(owner, ".")
	module := owner
	if before, _, cutOK := strings.Cut(owner, "."); cutOK {
		module = before
	}

	for _, name := range attrNames {
		if seen[name] {
			continue
		}
		seen[name] = true

		doc, hasDoc := c.docs.LookupMember(owner, name)
		attrVal, hasVal := safeAttr(hasAttrs, name)
		kind := KindFunction

		switch {
		case hasVal:
			_, isCallable := attrVal.(starlark.Callable)
			_, isSubHasAttrs := attrVal.(starlark.HasAttrs)
			_, isStructMod := attrVal.(*starlarkstruct.Module)

			switch {
			case isStructMod:
				kind = KindNamespace
				subKey := owner + "." + name
				if _, exists := c.members[subKey]; !exists {
					c.members[subKey] = c.attrSymbols(attrVal, subKey, visiting)
				}
				if _, exists := c.factoryReturns[subKey]; !exists {
					c.factoryReturns[subKey] = subKey
				}
			case isSubHasAttrs && !isCallable && !isBuiltinValue(attrVal):
				subType := attrVal.Type()
				isSubNS := isModuleOwner ||
					((!hasDoc || !doc.IsProperty) &&
						subType != "" &&
						!strings.EqualFold(subType, owner) &&
						strings.EqualFold(subType, module+"."+name))
				if isSubNS {
					kind = KindNamespace
					subKey := owner + "." + name
					if isModuleOwner {
						if _, exists := c.members[subKey]; !exists {
							c.members[subKey] = c.attrSymbols(attrVal, subKey, visiting)
						}
						if _, exists := c.factoryReturns[subKey]; !exists {
							c.factoryReturns[subKey] = subKey
						}
					} else if _, exists := c.factoryReturns[subKey]; !exists && strings.Contains(subType, ".") {
						c.factoryReturns[subKey] = subType
					}
				} else {
					kind = KindProperty
				}
			case isCallable:
				kind = KindFunction
			case isModuleOwner:
				kind = KindConstant
			default:
				kind = KindProperty
			}
		case hasDoc && doc.IsProperty:
			kind = KindProperty
		}

		sym := Symbol{
			Name:  name,
			Owner: owner,
			Kind:  kind,
		}
		if hasDoc {
			sym.Doc = doc.Doc
			sym.Signature = doc.Signature
			sym.Params = doc.Params
			sym.Returns = doc.Returns
		}

		// Sort try_ variants after plain variants
		if strings.HasPrefix(name, "try_") {
			sym.SortText = "9" + name
		} else {
			sym.SortText = "0" + name
		}

		out = append(out, sym)
	}

	slices.SortFunc(out, func(a, b Symbol) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

func (c *Catalog) globalSymbol(name string, val starlark.Value) Symbol {
	sym := Symbol{
		Name: name,
		Kind: KindVariable,
	}
	if _, ok := val.(*starlark.Builtin); ok {
		sym.Kind = KindFunction
	}
	if doc, found := c.docs.LookupGlobal(name); found {
		sym.Doc = doc.Doc
		sym.Signature = doc.Signature
		sym.Params = doc.Params
		sym.Returns = doc.Returns
	}
	return sym
}

// Globals returns all top-level symbols (namespaces, aliases, predeclared).
func (c *Catalog) Globals() []Symbol {
	return c.globals
}

// Members returns symbols exposed by an owner (module name or object type).
func (c *Catalog) Members(owner string) []Symbol {
	return c.members[owner]
}

// IsModule reports whether name is a registered module namespace.
func (c *Catalog) IsModule(name string) bool {
	_, ok := c.modules[name]
	return ok
}

// LookupModule returns the description for a module namespace.
func (c *Catalog) LookupModule(name string) (string, bool) {
	desc, ok := c.modules[name]
	return desc, ok
}

// FactoryReturns returns the object type returned by a callee expression.
func (c *Catalog) FactoryReturns(callee string) (string, bool) {
	typ, ok := c.factoryReturns[callee]
	return typ, ok
}

// FactoryReturnMappings returns a shallow clone of all registered factory return mappings.
func (c *Catalog) FactoryReturnMappings() map[string]string {
	return maps.Clone(c.factoryReturns)
}

// Owners returns all owner keys (module names and object types) with member symbols.
func (c *Catalog) Owners() []string {
	owners := make([]string, 0, len(c.members))
	for owner := range c.members {
		owners = append(owners, owner)
	}
	return owners
}

// TypesForModule returns sorted exported object type keys belonging to moduleName
// (e.g., "k8s.client", "k8s.controller", "k8s.webhook").
func (c *Catalog) TypesForModule(moduleName string) []string {
	prefix := moduleName + "."
	var out []string
	for owner := range c.members {
		if strings.HasPrefix(owner, prefix) && !c.IsModule(owner) {
			out = append(out, owner)
		}
	}
	slices.Sort(out)
	return out
}

// LookupGlobal finds documentation for a top-level global name.
func (c *Catalog) LookupGlobal(name string) (Symbol, bool) {
	sym, ok := c.globalByName[name]
	return sym, ok
}

// LookupMember finds documentation for a member on an owner.
func (c *Catalog) LookupMember(owner, name string) (Symbol, bool) {
	if byName, ownerKnown := c.memberByName[owner]; ownerKnown {
		sym, ok := byName[name]
		return sym, ok
	}
	// Fall back to doc index only when owner is not in this edition's runtime registry.
	if doc, found := c.docs.LookupMember(owner, name); found {
		kind := KindFunction
		if doc.IsProperty {
			kind = KindProperty
		}
		return Symbol{
			Name:      name,
			Owner:     owner,
			Kind:      kind,
			Doc:       doc.Doc,
			Signature: doc.Signature,
			Params:    doc.Params,
			Returns:   doc.Returns,
		}, true
	}
	return Symbol{}, false
}

// Modules returns all registered module names and descriptions.
func (c *Catalog) Modules() map[string]string {
	out := make(map[string]string, len(c.modules))
	maps.Copy(out, c.modules)
	return out
}
