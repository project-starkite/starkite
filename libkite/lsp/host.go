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

const maxResolveTypeDepth = 16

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
	return h.resolveType(req, 0)
}

func (h *Host) resolveType(req starlsp.TypeRequest, depth int) (string, bool) {
	if depth > maxResolveTypeDepth {
		return "", false
	}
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
			if base, found := h.resolveOwner(owner, req, depth); found {
				if typ, ok := h.cat.FactoryReturns(base + "." + member); ok {
					return typ, true
				}
			}
		}
	}

	// Dotted property or sub-namespace access: client.finalizer, client.condition, k8s.finalizer.
	if owner, member, ok := splitLast(expr); ok {
		if base, found := h.resolveOwner(owner, req, depth); found {
			if typ, ok := h.cat.FactoryReturns(base + "." + member); ok {
				return typ, true
			}
		}
	}

	if depth == 0 {
		if owner, ok := h.resolveStructType(req); ok {
			return owner, true
		}
	}
	return "", false
}

func (h *Host) resolveOwner(owner string, req starlsp.TypeRequest, depth int) (string, bool) {
	if req.Resolve != nil {
		if base, found := req.Resolve(owner); found {
			return base, true
		}
	}
	return h.resolveType(starlsp.TypeRequest{
		Expr:     owner,
		Document: req.Document,
		Resolve:  req.Resolve,
	}, depth+1)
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
	case catalog.KindConstant:
		return starlsp.KindConstant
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

type delimSpan struct {
	open byte
	pos  int
}

type exprScanResult struct {
	lastTopDot int
	outerOpen  int
	closedCall bool
	balanced   bool
}

func isIdentContinue(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z') || c0 == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentContinue(s[i]) {
			return false
		}
	}
	return true
}

func isRawQuotePrefix(expr string, quoteIdx int) bool {
	if quoteIdx == 0 {
		return false
	}
	prev := expr[quoteIdx-1]
	if prev != 'r' && prev != 'R' {
		return false
	}
	start := quoteIdx - 1
	if start > 0 && (expr[start-1] == 'b' || expr[start-1] == 'B') {
		start--
	}
	return start == 0 || !isIdentContinue(expr[start-1])
}

func scanExpr(expr string) exprScanResult {
	res := exprScanResult{
		lastTopDot: -1,
		outerOpen:  -1,
	}
	var stack []delimSpan
	var quote byte
	triple := false
	raw := false

	for i := 0; i < len(expr); {
		ch := expr[i]
		if quote != 0 {
			if !raw && ch == '\\' {
				i += 2
				continue
			}
			if triple {
				if (quote == '\'' && strings.HasPrefix(expr[i:], "'''")) ||
					(quote == '"' && strings.HasPrefix(expr[i:], `"""`)) {
					quote = 0
					triple = false
					raw = false
					i += 3
					continue
				}
			} else if ch == quote {
				quote = 0
				raw = false
			}
			i++
			continue
		}

		if strings.HasPrefix(expr[i:], "'''") {
			quote = '\''
			triple = true
			raw = isRawQuotePrefix(expr, i)
			i += 3
			continue
		}
		if strings.HasPrefix(expr[i:], `"""`) {
			quote = '"'
			triple = true
			raw = isRawQuotePrefix(expr, i)
			i += 3
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			triple = false
			raw = isRawQuotePrefix(expr, i)
			i++
			continue
		}

		switch ch {
		case '(', '[', '{':
			stack = append(stack, delimSpan{open: ch, pos: i})
		case ')', ']', '}':
			if len(stack) == 0 {
				return exprScanResult{lastTopDot: -1}
			}
			top := stack[len(stack)-1]
			if (ch == ')' && top.open != '(') ||
				(ch == ']' && top.open != '[') ||
				(ch == '}' && top.open != '{') {
				return exprScanResult{lastTopDot: -1}
			}
			stack = stack[:len(stack)-1]
			if i == len(expr)-1 && len(stack) == 0 && ch == ')' {
				res.outerOpen = top.pos
				res.closedCall = true
			}
		case '.':
			if len(stack) == 0 {
				res.lastTopDot = i
			}
		}
		i++
	}

	if quote != 0 || len(stack) != 0 {
		return exprScanResult{lastTopDot: -1}
	}
	res.balanced = true
	return res
}

// calleeOf returns the callee text of a call expression.
func calleeOf(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if !strings.HasSuffix(expr, ")") {
		return "", false
	}
	scan := scanExpr(expr)
	if !scan.balanced || !scan.closedCall || scan.outerOpen < 0 {
		return "", false
	}
	callee := strings.TrimSpace(expr[:scan.outerOpen])
	return callee, callee != ""
}

// splitLast splits "fs.path" into "fs" and "path", ignoring dots inside strings or brackets.
func splitLast(dotted string) (owner, member string, ok bool) {
	dotted = strings.TrimSpace(dotted)
	scan := scanExpr(dotted)
	if !scan.balanced || scan.lastTopDot <= 0 || scan.lastTopDot >= len(dotted)-1 {
		return "", "", false
	}
	owner = strings.TrimSpace(dotted[:scan.lastTopDot])
	member = strings.TrimSpace(dotted[scan.lastTopDot+1:])
	if owner == "" || !isSimpleIdent(member) {
		return "", "", false
	}
	return owner, member, true
}

var (
	_ starlsp.Host           = (*Host)(nil)
	_ starlsp.MemberProvider = (*Host)(nil)
	_ starlsp.TypeResolver   = (*Host)(nil)
	_ starlsp.LoadResolver   = (*Host)(nil)
	_ starlsp.Linter         = (*Host)(nil)
	_ starlsp.Documenter     = (*Host)(nil)
)
