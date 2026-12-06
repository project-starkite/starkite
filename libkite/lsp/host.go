// Package lsp adapts Starkite to the starlsp language server.
//
// The language server itself lives in github.com/M31-Labs/starlsp, which knows
// the Starlark specification and nothing else. This package supplies the parts
// that are specific to Starkite: the module registry as a set of completable
// names, the API reference documents as signatures and prose, the module
// loader's rules for resolving load(), and the runtime's own conventions as
// lints.
//
// Nothing here parses Starlark or speaks the protocol. That division is the
// point: a bug in completion is a bug in this package, and a bug in hover
// positioning is a bug in the server.
package lsp

import (
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/M31-Labs/starlsp"
	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/catalog"
)

// Host is the Starkite dialect, as the language server sees it.
type Host struct {
	newRegistry func(*libkite.ModuleConfig) *libkite.Registry

	once    sync.Once
	cat     *catalog.Catalog
	globals []starlsp.Symbol
	members map[string][]starlsp.Symbol

	mu        sync.RWMutex
	log       io.Writer
	structs   map[string]*structSchema
	fileCache map[string]cachedStarFile
}

// NewHost builds the Starkite host. The registry factory is the edition's own,
// so kitecloud completes the k8s module and kitecmd does not.
func NewHost(newRegistry func(*libkite.ModuleConfig) *libkite.Registry) *Host {
	return &Host{newRegistry: newRegistry}
}

// SetLog configures a writer for panic diagnostics recovered during host callbacks.
func (h *Host) SetLog(w io.Writer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.log = w
}

func (h *Host) logPanic(op string, r any) {
	h.mu.RLock()
	w := h.log
	h.mu.RUnlock()
	if w != nil {
		fmt.Fprintf(w, "starkite lsp host panic in %s: %v\n%s\n", op, r, debug.Stack())
	}
}

func (h *Host) Name() string { return "starkite" }

// build introspects the registry once, on first use, so a server that starts
// and is never used pays nothing.
func (h *Host) build() {
	h.once.Do(func() {
		h.cat = catalog.Build(h.newRegistry(&libkite.ModuleConfig{}))
		rawGlobals := h.cat.Globals()
		h.globals = make([]starlsp.Symbol, len(rawGlobals))
		for i, s := range rawGlobals {
			h.globals[i] = toLspSymbol(s)
		}
		owners := h.cat.Owners()
		h.members = make(map[string][]starlsp.Symbol, len(owners))
		for _, owner := range owners {
			rawMembers := h.cat.Members(owner)
			converted := make([]starlsp.Symbol, len(rawMembers))
			for i, s := range rawMembers {
				converted[i] = toLspSymbol(s)
			}
			h.members[owner] = converted
		}
	})
}

func (h *Host) Globals() (out []starlsp.Symbol) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("Globals", r)
			out = nil
		}
	}()
	h.build()
	return slices.Clone(h.globals)
}

func (h *Host) Members(owner string) (out []starlsp.Symbol) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("Members", r)
			out = nil
		}
	}()
	if strings.HasPrefix(owner, structOwnerPrefix) {
		return h.structMembers(owner)
	}
	h.build()
	return slices.Clone(h.members[owner])
}

// ResolveType maps a receiver expression to the module or object type whose
// members it exposes.
func (h *Host) ResolveType(req starlsp.TypeRequest) (typ string, found bool) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("ResolveType", r)
			typ, found = "", false
		}
	}()
	h.build()
	expr := strings.TrimSpace(req.Expr)
	if expr == "" {
		return "", false
	}

	if h.cat.IsModule(expr) || len(h.cat.Members(expr)) > 0 {
		return expr, true
	}

	callee, isCall := calleeOf(expr)
	if isCall {
		if typ, ok := h.cat.FactoryReturns(callee); ok {
			return typ, true
		}
		// A method call on an object that itself returns an object:
		// fs.path("x").parent.read_text(), client.controller("Deployment"), etc.
		if owner, member, ok := splitLast(callee); ok {
			if base, found := req.Resolve(owner); found {
				if typ, ok := h.cat.FactoryReturns(base + "." + member); ok {
					return typ, true
				}
			}
		}
	}

	// Dotted property or sub-namespace access: client.finalizer, client.condition, k8s.finalizer.
	if owner, member, ok := splitLast(expr); ok {
		if base, found := req.Resolve(owner); found {
			if typ, ok := h.cat.FactoryReturns(base + "." + member); ok {
				return typ, true
			}
		}
	}

	if owner, ok := h.resolveStructType(req); ok {
		return owner, true
	}
	return "", false
}

// Document supplies prose and a signature for a name whose value carries
// neither, which is every Starlark builtin.
func (h *Host) Document(owner, name string) (sym starlsp.Symbol, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("Document", r)
			sym, ok = starlsp.Symbol{}, false
		}
	}()
	if strings.HasPrefix(owner, structOwnerPrefix) {
		return h.structDocument(owner, name)
	}
	h.build()
	var catSym catalog.Symbol
	if owner != "" {
		catSym, ok = h.cat.LookupMember(owner, name)
	} else {
		catSym, ok = h.cat.LookupGlobal(name)
	}
	if !ok {
		return starlsp.Symbol{}, false
	}
	return toLspSymbol(catSym), true
}

func toLspSymbol(s catalog.Symbol) starlsp.Symbol {
	return starlsp.Symbol{
		Name:      s.Name,
		Owner:     s.Owner,
		Kind:      toLspKind(s.Kind),
		Doc:       s.Doc,
		Signature: s.Signature,
		Returns:   s.Returns,
		SortText:  s.SortText,
	}
}

func toLspKind(k catalog.Kind) starlsp.Kind {
	switch k {
	case catalog.KindNamespace:
		return starlsp.KindNamespace
	case catalog.KindFunction:
		return starlsp.KindFunction
	case catalog.KindVariable:
		return starlsp.KindVariable
	case catalog.KindProperty:
		return starlsp.KindProperty
	default:
		return starlsp.KindVariable
	}
}

// Lint reports the Starkite conventions the language does not know about.
func (h *Host) Lint(doc *starlsp.Document, file *syntax.File) (diags []starlsp.Diagnostic) {
	defer func() {
		if r := recover(); r != nil {
			h.logPanic("Lint", r)
			diags = nil
		}
	}()
	return h.conventionLints(doc, file)
}

// calleeOf returns the callee text of a call expression.
func calleeOf(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if !strings.HasSuffix(expr, ")") {
		return "", false
	}
	depth := 0
	for i := len(expr) - 1; i >= 0; i-- {
		switch expr[i] {
		case ')', ']', '}':
			depth++
		case '(', '[', '{':
			depth--
			if depth == 0 {
				callee := strings.TrimSpace(expr[:i])
				return callee, callee != ""
			}
		}
	}
	return "", false
}

// splitLast splits "fs.path" into "fs" and "path".
func splitLast(dotted string) (owner, member string, ok bool) {
	dot := strings.LastIndex(dotted, ".")
	if dot <= 0 || dot == len(dotted)-1 {
		return "", "", false
	}
	return dotted[:dot], dotted[dot+1:], true
}

var (
	_ starlsp.Host           = (*Host)(nil)
	_ starlsp.MemberProvider = (*Host)(nil)
	_ starlsp.TypeResolver   = (*Host)(nil)
	_ starlsp.LoadResolver   = (*Host)(nil)
	_ starlsp.Linter         = (*Host)(nil)
	_ starlsp.Documenter     = (*Host)(nil)
)
