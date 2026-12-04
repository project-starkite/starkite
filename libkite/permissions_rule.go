package libkite

import (
	"fmt"
	"net"
	"net/url"
	stdpath "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Rule represents a parsed permission pattern.
type Rule struct {
	Module    string   // Module name or "*"
	Category  string   // Category name or "*"
	Functions []string // Optional function-name filter; nil = any function in category
	Resource  string   // Resource glob pattern or ""
	Raw       string   // Original pattern string

	// Pre-computed fields for fast resource matching when Resource has not been mutated after setResource.
	compiledSrc   string
	slashPattern  string
	isAbsPattern  bool
	hasDoublestar bool
	patSegs       []string
}

func (r *Rule) setResource(res string) {
	r.Resource = res
	if res == "" {
		r.compiledSrc = ""
		r.slashPattern = ""
		r.isAbsPattern = false
		r.hasDoublestar = false
		r.patSegs = nil
		return
	}
	p := filepath.ToSlash(res)
	isAbs := isAbsPathPattern(p)
	if isAbs {
		p = canonicalizePatternWith(p, isExecPermission(r.Module, r.Category))
	}
	hasDS := strings.Contains(p, "**")
	var segs []string
	if hasDS && p != "**" {
		segs = strings.Split(p, "/")
	}
	r.compiledSrc = res
	r.slashPattern = p
	r.isAbsPattern = isAbs
	r.hasDoublestar = hasDS
	r.patSegs = segs
}

func parseRuleRaw(pattern string) (*Rule, error) {
	rule := &Rule{Raw: pattern}

	if idx := strings.Index(pattern, "("); idx != -1 {
		if !strings.HasSuffix(pattern, ")") {
			return nil, fmt.Errorf("unclosed parenthesis in pattern")
		}
		inner := pattern[idx+1 : len(pattern)-1]
		pattern = pattern[:idx]

		funcs, resource := splitFuncsAndResource(inner)
		rule.Functions = funcs
		rule.Resource = resource
	}

	parts := strings.SplitN(pattern, ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("pattern must be module.category, got %q", pattern)
	}

	rule.Module = parts[0]
	rule.Category = parts[1]

	if rule.Module == "" || rule.Category == "" {
		return nil, fmt.Errorf("module and category cannot be empty")
	}

	return rule, nil
}

// ParseRule parses a permission pattern string.
//
// Pattern grammar:
//
//	rule     := module "." category [ "(" [ funclist ":" ] resource ")" ]
//	funclist := func_name ("," func_name)*    bare names, no wildcards
//
// Examples:
//
//	"module.*"                                → any category, any function, any resource
//	"fs.read"                                 → category, any function, any resource
//	"fs.read(/etc/**)"                        → category, any function, scoped resource
//	"fs.read(read_file:*)"                    → single function, any resource
//	"fs.read(read_file,read_bytes:/etc/**)"   → multi-function, scoped resource
//	"*.*"                                     → catch-all
//
// Disambiguation: contents before the first ":" are a function list only if
// they match `ident(,ident)*`; otherwise the parenthesised content is a
// resource literal.
func ParseRule(pattern string) (*Rule, error) {
	rule, err := parseRuleRaw(pattern)
	if err != nil {
		return nil, err
	}
	if rule.Resource != "" {
		rule.setResource(rule.Resource)
	}
	return rule, nil
}

// splitFuncsAndResource splits paren contents into an optional function list
// and a resource. The colon is the separator; function lists must consist of
// bare identifiers separated by commas. Returns (nil, inner) when the contents
// don't contain a valid function-list prefix.
func splitFuncsAndResource(inner string) ([]string, string) {
	before, after, ok := strings.Cut(inner, ":")
	if !ok {
		return nil, inner
	}
	if strings.HasPrefix(after, "//") {
		return nil, inner
	}
	if len(before) == 1 && len(after) > 0 && (after[0] == '/' || after[0] == '\\') {
		return nil, inner
	}
	prefix := before
	if !isFuncList(prefix) {
		return nil, inner
	}
	return strings.Split(prefix, ","), after
}

// isFuncList reports whether s matches `ident(,ident)*` with non-empty idents.
func isFuncList(s string) bool {
	if s == "" {
		return false
	}
	for name := range strings.SplitSeq(s, ",") {
		if !isIdent(name) {
			return false
		}
	}
	return true
}

// isIdent reports whether s is a non-empty identifier of letters, digits, and
// underscore (no leading digit).
func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Matches checks if the rule matches the given operation.
func (r *Rule) Matches(module, category, function, resource string) bool {
	if r.Module != "*" && r.Module != module {
		return false
	}

	if r.Category != "*" && r.Category != category {
		return false
	}

	if r.Functions != nil {
		if !slices.Contains(r.Functions, function) {
			return false
		}
	}

	if r.Resource != "" {
		if resource == "" {
			return false
		}
		var pattern string
		var isAbs, hasDS bool
		var patSegs []string
		if r.compiledSrc == r.Resource && r.slashPattern != "" {
			pattern = r.slashPattern
			isAbs = r.isAbsPattern
			hasDS = r.hasDoublestar
			patSegs = r.patSegs
		} else {
			pattern = filepath.ToSlash(r.Resource)
			isAbs = isAbsPathPattern(pattern)
			if isAbs {
				pattern = canonicalizePatternWith(pattern, isExecPermission(r.Module, r.Category))
			}
			hasDS = strings.Contains(pattern, "**")
		}

		// Bare "*" or "**" matches any non-empty resource (filepath.Match
		// treats "*" as not crossing path separators, which surprises users).
		if pattern == "*" || pattern == "**" {
			return true
		}
		res := filepath.ToSlash(resource)
		if (module == "os" || module == "*") && (category == "exec" || category == "*") && !isAbs && !strings.Contains(pattern, "/") && !strings.Contains(pattern, "*") {
			base := filepath.Base(res)
			if base == pattern || (runtime.GOOS == "windows" && strings.EqualFold(trimWindowsExecExt(base), trimWindowsExecExt(pattern))) {
				return true
			}
		}
		if matched, handled := matchURLPattern(pattern, res); handled {
			return matched
		}
		matched, err := stdpath.Match(pattern, res)
		if err != nil {
			if before, ok := strings.CutSuffix(pattern, "**"); ok && (strings.HasSuffix(before, "/") || strings.HasSuffix(before, ":")) {
				return strings.HasPrefix(res, before)
			}
			return false
		}

		// Handle ** patterns (match any directory depth)
		if !matched && hasDS {
			if patSegs != nil {
				matched = matchDoublestarPrecompiled(pattern, patSegs, res)
			} else {
				matched = matchDoublestar(pattern, res)
			}
		}

		if !matched {
			return false
		}
	}

	return true
}

func matchURLPattern(pattern, res string) (matched bool, handled bool) {
	var patScheme, patRest string
	switch {
	case strings.HasPrefix(pattern, "http://"),
		strings.HasPrefix(pattern, "https://"),
		strings.HasPrefix(pattern, "postgres://"),
		strings.HasPrefix(pattern, "mysql://"):
		patScheme, patRest, _ = strings.Cut(pattern, "://")
	default:
		return false, false
	}

	u, err := url.Parse(res)
	if err != nil || !strings.EqualFold(u.Scheme, patScheme) || u.Host == "" {
		return false, true
	}

	isHTTP := patScheme == "http" || patScheme == "https"
	if isHTTP && u.User != nil {
		return false, true
	}

	host := strings.ToLower(u.Hostname())
	switch patRest {
	case "localhost*":
		return host == "localhost", true
	case "127.0.0.1*":
		return host == "127.0.0.1", true
	case "[::1]*":
		return host == "::1", true
	}

	patAuthority, patPath := splitURLPatternAuthorityAndPath(patRest)
	if !isHTTP {
		if atIdx := strings.LastIndex(patAuthority, "@"); atIdx != -1 {
			patUser := patAuthority[:atIdx]
			patAuthority = patAuthority[atIdx+1:]
			if patUser != "*" && patUser != "" {
				actualUser := ""
				if u.User != nil {
					actualUser = u.User.Username()
				}
				if ok, err := stdpath.Match(patUser, actualUser); err != nil || !ok {
					return false, true
				}
			}
		}
	}

	var patHost, patPort string
	var patHasPort bool
	if net.ParseIP(strings.Trim(patAuthority, "[]")) != nil {
		patHost = strings.Trim(patAuthority, "[]")
	} else {
		patHost, patPort, patHasPort = SplitEndpointHostPort(patAuthority)
	}

	resPort := u.Port()
	if patHasPort {
		effPort := resPort
		if effPort == "" {
			switch strings.ToLower(patScheme) {
			case "https":
				effPort = "443"
			case "http":
				effPort = "80"
			case "postgres":
				effPort = "5432"
			case "mysql":
				effPort = "3306"
			}
		}
		if patPort != "*" && patPort != effPort {
			return false, true
		}
	} else if resPort != "" {
		return false, true
	}

	cleanPatHost := strings.ToLower(strings.Trim(patHost, "[]"))
	if _, cidrNet, err := net.ParseCIDR(cleanPatHost); err == nil {
		ip := net.ParseIP(host)
		if ip == nil || !cidrNet.Contains(ip) {
			return false, true
		}
	} else if strings.ContainsAny(cleanPatHost, "*?[") {
		if ok, err := stdpath.Match(cleanPatHost, host); err != nil || !ok {
			return false, true
		}
	} else if host != cleanPatHost {
		return false, true
	}

	if patPath == "" || patPath == "/*" || patPath == "/**" {
		return true, true
	}
	resPath := u.Path
	if resPath == "" {
		resPath = "/"
	}
	if ok, err := stdpath.Match(patPath, resPath); err == nil && ok {
		return true, true
	}
	if strings.Contains(patPath, "**") && matchDoublestar(patPath, resPath) {
		return true, true
	}
	return false, true
}

func splitURLPatternAuthorityAndPath(patRest string) (string, string) {
	slash1 := strings.IndexByte(patRest, '/')
	if slash1 == -1 {
		return patRest, ""
	}
	if slash2Rel := strings.IndexByte(patRest[slash1+1:], '/'); slash2Rel != -1 {
		cand := patRest[:slash1+1+slash2Rel]
		h, _, _ := SplitEndpointHostPort(cand)
		if _, _, err := net.ParseCIDR(strings.Trim(h, "[]")); err == nil {
			return cand, patRest[slash1+1+slash2Rel:]
		}
	} else {
		h, _, _ := SplitEndpointHostPort(patRest)
		if _, _, err := net.ParseCIDR(strings.Trim(h, "[]")); err == nil {
			return patRest, ""
		}
	}
	return patRest[:slash1], patRest[slash1:]
}

// CanonicalizePath resolves a path to an absolute, cleaned physical path by
// evaluating symlinks on the longest existing ancestor prefix. This prevents
// lexical ".." traversal and symlink escapes out of $CWD- or directory-scoped
// permission rules, even when the leaf target does not yet exist on disk.
func CanonicalizePath(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	return evalSymlinksLongestPrefix(abs)
}

func isExecPermission(module, category string) bool {
	return (module == "os" || module == "*") && (category == "exec" || category == "shell")
}

// CanonicalizeExecPath resolves a binary path to its canonical physical path
// while preserving the invoked applet name for multi-call binaries (busybox,
// toybox, coreutils) so exec rules match the applet rather than the dispatcher.
func CanonicalizeExecPath(path string) string {
	canonical := CanonicalizePath(path)
	if canonical == "" {
		return canonical
	}
	canonBase := strings.ToLower(strings.TrimSuffix(filepath.Base(canonical), ".exe"))
	origBase := filepath.Base(filepath.Clean(path))
	switch canonBase {
	case "busybox", "toybox", "coreutils":
		if !strings.EqualFold(strings.TrimSuffix(origBase, ".exe"), canonBase) {
			parent := CanonicalizePath(filepath.Dir(path))
			return filepath.Join(parent, origBase)
		}
	}
	return canonical
}

func evalSymlinksLongestPrefix(absPath string) string {
	curr := filepath.Clean(absPath)
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(curr); err == nil {
			for _, t := range slices.Backward(tail) {
				resolved = filepath.Join(resolved, t)
			}
			return filepath.Clean(resolved)
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return filepath.Clean(absPath)
		}
		tail = append(tail, filepath.Base(curr))
		curr = parent
	}
}

func isWindowsDriveAbs(p string) bool {
	return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func isAbsPathPattern(p string) bool {
	return strings.HasPrefix(p, "/") || filepath.IsAbs(p) || isWindowsDriveAbs(p)
}

func canonicalizePattern(pattern string) string {
	return canonicalizePatternWith(pattern, false)
}

func canonicalizePatternWith(pattern string, isExec bool) string {
	slashed := filepath.ToSlash(pattern)
	if !filepath.IsAbs(pattern) {
		if isWindowsDriveAbs(slashed) {
			return slashed
		}
		return pattern
	}
	idx := strings.IndexAny(slashed, "*?[")
	if idx == -1 {
		if isExec {
			return filepath.ToSlash(CanonicalizeExecPath(pattern))
		}
		return filepath.ToSlash(CanonicalizePath(pattern))
	}
	slashIdx := strings.LastIndex(slashed[:idx], "/")
	if slashIdx <= 0 {
		return slashed
	}
	prefixArg := slashed[:slashIdx]
	if slashIdx == 2 && isWindowsDriveAbs(slashed) {
		prefixArg = slashed[:3]
	}
	prefix := strings.TrimRight(filepath.ToSlash(CanonicalizePath(prefixArg)), "/")
	return prefix + slashed[slashIdx:]
}

// expandPathVariables substitutes $CWD and $HOME in a resource pattern. An
// empty replacement leaves the variable in place (so a misconfigured rule
// fails closed rather than matching the empty path).
func expandPathVariables(pattern, cwd, home string) string {
	if cwd != "" {
		pattern = strings.ReplaceAll(pattern, "$CWD", filepath.ToSlash(cwd))
	}
	if home != "" {
		pattern = strings.ReplaceAll(pattern, "$HOME", filepath.ToSlash(home))
	}
	return pattern
}

// matchDoublestar handles ** glob patterns that match any directory depth.
func matchDoublestar(pattern, path string) bool {
	pattern = filepath.ToSlash(pattern)
	path = filepath.ToSlash(path)

	if pattern == "**" {
		return true
	}

	// Fast path for scheme prefix wildcard (e.g. "sqlite:**", "postgres:**").
	if before, ok := strings.CutSuffix(pattern, "**"); ok && strings.HasSuffix(before, ":") && !strings.ContainsAny(before, "*?[") {
		return strings.HasPrefix(path, before)
	}

	patSegs := strings.Split(pattern, "/")
	pathSegs := strings.Split(path, "/")
	return matchSegments(patSegs, pathSegs)
}

func matchDoublestarPrecompiled(pattern string, patSegs []string, path string) bool {
	if before, ok := strings.CutSuffix(pattern, "**"); ok && strings.HasSuffix(before, ":") && !strings.ContainsAny(before, "*?[") {
		return strings.HasPrefix(path, before)
	}
	pathSegs := strings.Split(path, "/")
	return matchSegments(patSegs, pathSegs)
}

func matchSegments(patSegs, pathSegs []string) bool {
	for len(patSegs) > 0 {
		if patSegs[0] == "**" {
			for len(patSegs) > 1 && patSegs[1] == "**" {
				patSegs = patSegs[1:]
			}
			if len(patSegs) == 1 {
				return true
			}
			for i := 0; i <= len(pathSegs); i++ {
				if matchSegments(patSegs[1:], pathSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(pathSegs) == 0 {
			return false
		}
		segPat := strings.ReplaceAll(patSegs[0], "**", "*")
		matched, err := stdpath.Match(segPat, pathSegs[0])
		if err != nil || !matched {
			return false
		}
		patSegs = patSegs[1:]
		pathSegs = pathSegs[1:]
	}
	return len(pathSegs) == 0
}
