package lint

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite"
)

// Options configures linter execution.
type Options struct {
	EnableDeprecations bool
	EnableSandboxHints bool
	EnableLoadCheck    bool
	EnableConventions  bool
	CallerDir          string
	KnownModules       map[string]bool
}

var defaultKnownModules = map[string]bool{
	"args": true, "base64": true, "concur": true, "containers": true, "csv": true,
	"fleet": true, "fmt": true, "fs": true, "gzip": true, "hash": true,
	"http": true, "inventory": true, "io": true, "json": true, "k8s": true,
	"log": true, "mcp": true, "os": true, "regexp": true, "retry": true,
	"runtime": true, "sandbox": true, "sql": true, "ssh": true, "strings": true,
	"table": true, "template": true, "test": true, "time": true, "uuid": true,
	"vars": true, "yaml": true, "zip": true,
}

// DefaultOptions returns standard linter configuration with all rules enabled.
func DefaultOptions(callerDir string) Options {
	return Options{
		EnableDeprecations: true,
		EnableSandboxHints: true,
		EnableLoadCheck:    true,
		EnableConventions:  true,
		CallerDir:          callerDir,
		KnownModules:       maps.Clone(defaultKnownModules),
	}
}

// Lint inspects a parsed Starlark file and returns all diagnostic findings.
func Lint(file *syntax.File, filename string, opts Options) []Diagnostic {
	if file == nil {
		return nil
	}

	if opts.CallerDir == "" && filename != "" {
		opts.CallerDir = filepath.Dir(filename)
	}

	var diags []Diagnostic

	if opts.EnableConventions {
		diags = append(diags, checkTopLevelMain(file, filename)...)
	}

	if opts.EnableConventions || opts.EnableDeprecations || opts.EnableSandboxHints {
		inspectScope(file.Stmts, filename, opts, &diags)
	}

	if opts.EnableLoadCheck {
		diags = append(diags, checkLoads(file, filename, opts)...)
	}

	return diags
}

// checkTopLevelMain implements L001.
func checkTopLevelMain(file *syntax.File, filename string) []Diagnostic {
	var diags []Diagnostic
	definesMain := false
	var mainCalls []*syntax.CallExpr

	for _, stmt := range file.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			if s.Name != nil && s.Name.Name == "main" {
				definesMain = true
			}
		case *syntax.ExprStmt:
			if call, ok := s.X.(*syntax.CallExpr); ok {
				if ident, ok := call.Fn.(*syntax.Ident); ok && ident.Name == "main" {
					mainCalls = append(mainCalls, call)
				}
			}
		}
	}

	if definesMain {
		for _, call := range mainCalls {
			diags = append(diags, Diagnostic{
				File:     filename,
				Range:    SpanFromNode(call),
				Severity: SeverityHint,
				Code:     CodeTopLevelMain,
				Source:   "kite",
				Message:  "the runtime detects this top-level call and skips its automatic main() invocation",
			})
		}
	}
	return diags
}

type tryAssignment struct {
	name    string
	node    syntax.Node
	checked bool
}

func cloneActiveTry(m map[string][]int) map[string][]int {
	out := make(map[string][]int, len(m))
	for k, v := range m {
		out[k] = slices.Clone(v)
	}
	return out
}

func unionActiveTry(a, b map[string][]int) map[string][]int {
	out := cloneActiveTry(a)
	for k, v := range b {
		existing := out[k]
		for _, idx := range v {
			if !slices.Contains(existing, idx) {
				existing = append(existing, idx)
			}
		}
		out[k] = existing
	}
	return out
}

func markTruthChecked(expr syntax.Expr, mark func(string)) {
	for expr != nil {
		switch e := expr.(type) {
		case *syntax.ParenExpr:
			expr = e.X
		case *syntax.Ident:
			mark(e.Name)
			return
		case *syntax.UnaryExpr:
			if e.Op != syntax.NOT {
				return
			}
			expr = e.X
		case *syntax.BinaryExpr:
			if e.Op != syntax.AND && e.Op != syntax.OR {
				return
			}
			markTruthChecked(e.X, mark)
			expr = e.Y
		default:
			return
		}
	}
}

// inspectScope walks statements in a single pass for L002 (try_ checks),
// L003 (deprecations), and L004 (sandbox hints), isolating L002 tracking per def scope
// while still inspecting default parameter expressions in the enclosing scope.
func inspectScope(stmts []syntax.Stmt, filename string, opts Options, diags *[]Diagnostic) {
	var assignments []tryAssignment
	var activeTry map[string][]int
	if opts.EnableConventions {
		activeTry = make(map[string][]int)
	}

	markChecked := func(name string) {
		for _, idx := range activeTry[name] {
			assignments[idx].checked = true
		}
	}

	var visit func(n syntax.Node) bool
	walkStmts := func(branch []syntax.Stmt) {
		for _, stmt := range branch {
			syntax.Walk(stmt, visit)
		}
	}

	visit = func(n syntax.Node) bool {
		switch s := n.(type) {
		case *syntax.DefStmt:
			for _, param := range s.Params {
				syntax.Walk(param, visit)
			}
			inspectScope(s.Body, filename, opts, diags)
			return false

		case *syntax.ExprStmt:
			if opts.EnableConventions {
				if call, ok := s.X.(*syntax.CallExpr); ok && isTryCall(call) {
					*diags = append(*diags, Diagnostic{
						File:     filename,
						Range:    SpanFromNode(call),
						Severity: SeverityWarning,
						Code:     CodeUncheckedTry,
						Source:   "kite",
						Message:  "result of try_ call is discarded: check res.ok or call the plain variant to raise on failure",
					})
				}
			}

		case *syntax.AssignStmt:
			// Walk RHS before updating activeTry so expressions like `res = f(res.ok)`
			// check the previous binding rather than the new assignment.
			syntax.Walk(s.RHS, visit)
			if s.Op != syntax.EQ {
				syntax.Walk(s.LHS, visit)
			} else if opts.EnableConventions {
				if target, ok := s.LHS.(*syntax.Ident); ok {
					if call, ok := s.RHS.(*syntax.CallExpr); ok && isTryCall(call) {
						idx := len(assignments)
						assignments = append(assignments, tryAssignment{
							name: target.Name,
							node: s.LHS,
						})
						activeTry[target.Name] = []int{idx}
					} else {
						delete(activeTry, target.Name)
					}
				}
			}
			return false

		case *syntax.IfStmt:
			if s.Cond != nil {
				if opts.EnableConventions {
					markTruthChecked(s.Cond, markChecked)
				}
				syntax.Walk(s.Cond, visit)
			}
			if opts.EnableConventions {
				before := cloneActiveTry(activeTry)
				walkStmts(s.True)
				trueActive := activeTry
				activeTry = cloneActiveTry(before)
				walkStmts(s.False)
				falseActive := activeTry
				activeTry = unionActiveTry(trueActive, falseActive)
			} else {
				walkStmts(s.True)
				walkStmts(s.False)
			}
			return false

		case *syntax.CondExpr:
			if opts.EnableConventions && s.Cond != nil {
				markTruthChecked(s.Cond, markChecked)
			}

		case *syntax.DotExpr:
			if opts.EnableConventions && s.Name != nil {
				switch s.Name.Name {
				case "ok", "error", "err":
					if ident, ok := s.X.(*syntax.Ident); ok {
						markChecked(ident.Name)
					}
				}
			}

		case *syntax.CallExpr:
			if opts.EnableConventions {
				if fn, ok := s.Fn.(*syntax.Ident); ok && fn.Name == "bool" && len(s.Args) == 1 {
					if argIdent, ok := s.Args[0].(*syntax.Ident); ok {
						markChecked(argIdent.Name)
					}
				}
			}
			if opts.EnableDeprecations || opts.EnableSandboxHints {
				checkCallNode(s, filename, opts, diags)
			}
		}
		return true
	}

	walkStmts(stmts)

	if opts.EnableConventions {
		for _, a := range assignments {
			if !a.checked {
				*diags = append(*diags, Diagnostic{
					File:     filename,
					Range:    SpanFromNode(a.node),
					Severity: SeverityWarning,
					Code:     CodeUncheckedTry,
					Source:   "kite",
					Message: fmt.Sprintf("a try_ call returns a Result: read %s.ok before %s.value, or call the plain variant to raise on failure",
						a.name, a.name),
				})
			}
		}
	}
}

func isTryCall(call *syntax.CallExpr) bool {
	switch fn := call.Fn.(type) {
	case *syntax.Ident:
		return hasTryPrefix(fn.Name)
	case *syntax.DotExpr:
		return fn.Name != nil && hasTryPrefix(fn.Name.Name)
	}
	return false
}

func hasTryPrefix(name string) bool {
	return len(name) > 4 && strings.HasPrefix(name, "try_")
}

var (
	osExecMembers = map[string]bool{
		"exec": true, "try_exec": true,
		"shell": true, "try_shell": true,
		"sh": true, "try_sh": true,
		"bash": true, "try_bash": true,
		"zsh": true, "try_zsh": true,
		"cmdexe": true, "try_cmdexe": true,
		"powershell": true, "try_powershell": true,
	}
	fsWriteMembers = map[string]bool{
		"write_text": true, "try_write_text": true,
		"write_bytes": true, "try_write_bytes": true,
	}
	fsReadMembers = map[string]bool{
		"path": true, "try_path": true,
		"read_text": true, "try_read_text": true,
		"read_bytes": true, "try_read_bytes": true,
		"exists": true, "try_exists": true,
		"glob": true, "try_glob": true,
	}
	k8sAdminMembers = map[string]bool{
		"debug_node": true, "try_debug_node": true,
		"create_token": true, "try_create_token": true,
		"certificate_approve": true, "try_certificate_approve": true,
		"certificate_deny": true, "try_certificate_deny": true,
	}
)

func extractCallTarget(call *syntax.CallExpr) (owner, member, display string, ok bool) {
	switch fn := call.Fn.(type) {
	case *syntax.DotExpr:
		if fn.Name == nil {
			return "", "", "", false
		}
		recv, isIdent := fn.X.(*syntax.Ident)
		if !isIdent {
			return "", "", "", false
		}
		return recv.Name, fn.Name.Name, recv.Name + "." + fn.Name.Name, true
	case *syntax.Ident:
		return "", fn.Name, fn.Name, true
	default:
		return "", "", "", false
	}
}

func extractStringArgLiteral(call *syntax.CallExpr, kwNames ...string) (*syntax.Literal, string, bool) {
	var pos0 *syntax.Literal
	for i, arg := range call.Args {
		if b, ok := arg.(*syntax.BinaryExpr); ok && b.Op == syntax.EQ {
			if k, ok := b.X.(*syntax.Ident); ok && slices.Contains(kwNames, k.Name) {
				if lit, ok := b.Y.(*syntax.Literal); ok {
					if p, ok := lit.Value.(string); ok {
						return lit, p, true
					}
				}
			}
			continue
		}
		if i == 0 {
			if lit, ok := arg.(*syntax.Literal); ok {
				pos0 = lit
			}
		}
	}
	if pos0 != nil {
		if p, ok := pos0.Value.(string); ok {
			return pos0, p, true
		}
	}
	return nil, "", false
}

// checkCallNode implements L003 and L004 for a call expression.
func checkCallNode(call *syntax.CallExpr, filename string, opts Options, diags *[]Diagnostic) {
	owner, member, display, ok := extractCallTarget(call)
	if !ok {
		return
	}

	// L003: Deprecations
	if opts.EnableDeprecations && owner != "" {
		if msg, deprecated := DeprecatedMessage(owner, member); deprecated {
			*diags = append(*diags, Diagnostic{
				File:     filename,
				Range:    SpanFromNode(call.Fn),
				Severity: SeverityWarning,
				Code:     CodeDeprecatedSymbol,
				Source:   "kite",
				Message:  msg,
				Target:   display,
			})
		}
	}

	if !opts.EnableSandboxHints {
		return
	}

	// L004: Subprocess execution check (qualified os.* and bare global aliases)
	if (owner == "os" || owner == "") && osExecMembers[member] {
		*diags = append(*diags, Diagnostic{
			File:     filename,
			Range:    SpanFromNode(call),
			Severity: SeverityHint,
			Code:     CodeSandboxPolicy,
			Source:   "kite",
			Message:  fmt.Sprintf("operation '%s' executes external binaries and requires sandbox execution permissions (--sandbox-exec-allow)", display),
		})
	}

	// L004: Privileged port binding check (http.server / http.try_server / http.serve / http.try_serve)
	if owner == "http" && (member == "server" || member == "try_server" || member == "serve" || member == "try_serve") {
		for _, arg := range call.Args {
			if b, ok := arg.(*syntax.BinaryExpr); ok && b.Op == syntax.EQ {
				if k, ok := b.X.(*syntax.Ident); ok && k.Name == "port" {
					if lit, ok := b.Y.(*syntax.Literal); ok {
						if port, err := strconv.Atoi(fmt.Sprintf("%v", lit.Value)); err == nil && port > 0 && port < 1024 {
							*diags = append(*diags, Diagnostic{
								File:     filename,
								Range:    SpanFromNode(arg),
								Severity: SeverityWarning,
								Code:     CodeSandboxPolicy,
								Source:   "kite",
								Message:  fmt.Sprintf("binding port %d requires root privilege; standard unprivileged execution should use ports >= 1024", port),
							})
						}
					}
				}
			}
		}
	}

	// L004: Sensitive filesystem path check (qualified fs.* and bare global aliases)
	if owner == "fs" || owner == "" {
		switch {
		case fsWriteMembers[member]:
			if lit, p, ok := extractStringArgLiteral(call, "path"); ok && IsSensitivePath(p) {
				*diags = append(*diags, Diagnostic{
					File:     filename,
					Range:    SpanFromNode(lit),
					Severity: SeverityWarning,
					Code:     CodeSandboxPolicy,
					Source:   "kite",
					Message:  fmt.Sprintf("mutating path %q outside workspace requires write permission (--sandbox-path-write)", p),
				})
			}
		case fsReadMembers[member]:
			if lit, p, ok := extractStringArgLiteral(call, "path", "pattern"); ok && IsSensitivePath(p) {
				*diags = append(*diags, Diagnostic{
					File:     filename,
					Range:    SpanFromNode(lit),
					Severity: SeverityWarning,
					Code:     CodeSandboxPolicy,
					Source:   "kite",
					Message:  fmt.Sprintf("accessing path %q outside workspace requires read permission (--sandbox-path-read)", p),
				})
			}
		}
	}

	// L004: Kubernetes administrative capability check
	if owner == "k8s" && k8sAdminMembers[member] {
		*diags = append(*diags, Diagnostic{
			File:     filename,
			Range:    SpanFromNode(call),
			Severity: SeverityHint,
			Code:     CodeSandboxPolicy,
			Source:   "kite",
			Message:  fmt.Sprintf("operation 'k8s.%s' is privileged and requires administrative call permissions (--sandbox-call-allow=k8s.admin)", member),
		})
	}
}

// checkLoads implements L005.
func checkLoads(file *syntax.File, filename string, opts Options) []Diagnostic {
	var diags []Diagnostic
	callerDir := opts.CallerDir
	if callerDir == "" && filename != "" {
		callerDir = filepath.Dir(filename)
	}

	for _, stmt := range file.Stmts {
		loadStmt, ok := stmt.(*syntax.LoadStmt)
		if !ok || loadStmt.Module == nil {
			continue
		}

		target := loadStmt.ModuleName()

		// 1. Check for bare .star file without path prefix
		if strings.HasSuffix(target, ".star") && !libkite.IsPathRef(target) {
			diags = append(diags, Diagnostic{
				File:     filename,
				Range:    SpanFromNode(loadStmt.Module),
				Severity: SeverityError,
				Code:     CodeUnresolvedLoad,
				Source:   "kite",
				Message:  fmt.Sprintf("bare .star name %q is invalid: use relative path prefix %q", target, "./"+target),
			})
			continue
		}

		// 2. Relative or absolute import check (POSIX and Windows path syntax)
		if libkite.IsPathRef(target) {
			resolvedPath := target
			if !filepath.IsAbs(resolvedPath) && filepath.VolumeName(resolvedPath) == "" {
				rel := filepath.FromSlash(strings.ReplaceAll(resolvedPath, "\\", "/"))
				if callerDir != "" {
					resolvedPath = filepath.Join(callerDir, rel)
				} else {
					resolvedPath = rel
				}
			}

			// Check exact path first
			info, err := os.Stat(resolvedPath)
			if err == nil && info.IsDir() {
				// Directory module: must have both main.star and mod.yaml
				entryPath := filepath.Join(resolvedPath, libkite.EntryFile)
				if entryInfo, entryErr := os.Stat(entryPath); entryErr != nil || entryInfo.IsDir() {
					diags = append(diags, Diagnostic{
						File:     filename,
						Range:    SpanFromNode(loadStmt.Module),
						Severity: SeverityError,
						Code:     CodeUnresolvedLoad,
						Source:   "kite",
						Message:  fmt.Sprintf("directory module %q contains no %s entry point", target, libkite.EntryFile),
					})
					continue
				}
				manifestPath := filepath.Join(resolvedPath, libkite.ManifestFile)
				if manifestInfo, manifestErr := os.Stat(manifestPath); manifestErr != nil || manifestInfo.IsDir() {
					diags = append(diags, Diagnostic{
						File:     filename,
						Range:    SpanFromNode(loadStmt.Module),
						Severity: SeverityError,
						Code:     CodeUnresolvedLoad,
						Source:   "kite",
						Message:  fmt.Sprintf("directory module %q contains no %s manifest", target, libkite.ManifestFile),
					})
				}
				continue
			}

			// If exact path not found and does not have .star suffix, check with .star
			if err != nil && !strings.HasSuffix(resolvedPath, ".star") {
				starPath := resolvedPath + ".star"
				info, err = os.Stat(starPath)
			}

			if err != nil || (info != nil && info.IsDir()) {
				diags = append(diags, Diagnostic{
					File:     filename,
					Range:    SpanFromNode(loadStmt.Module),
					Severity: SeverityError,
					Code:     CodeUnresolvedLoad,
					Source:   "kite",
					Message:  fmt.Sprintf("cannot resolve load target %q: file not found on disk", target),
				})
			}
			continue
		}

		// 3. Built-in module vs installed module check
		if !strings.Contains(target, "/") {
			// Bare name that isn't a known module namespace
			if opts.KnownModules != nil && !opts.KnownModules[target] {
				diags = append(diags, Diagnostic{
					File:     filename,
					Range:    SpanFromNode(loadStmt.Module),
					Severity: SeverityWarning,
					Code:     CodeUnresolvedLoad,
					Source:   "kite",
					Message:  fmt.Sprintf("unknown module %q: built-in modules do not require load()", target),
				})
			}
		}
	}

	return diags
}
