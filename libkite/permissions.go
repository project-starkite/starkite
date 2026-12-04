package libkite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"go.starlark.net/starlark"
)

// permissionKey is the thread.Local key for the permission checker.
const permissionKey = "libkite.permissions"

// moduleOriginKey is the thread.Local key holding the label of the loaded
// module whose code the thread runs, for denial attribution.
const moduleOriginKey = "libkite.moduleOrigin"

// PermissionDefault specifies default behavior when no rule matches.
type PermissionDefault int

const (
	// DefaultDeny denies operations when no rule matches (secure).
	DefaultDeny PermissionDefault = iota
	// DefaultAllow allows operations when no rule matches (permissive).
	DefaultAllow
)

// PermissionConfig defines the permission policy for a runtime.
type PermissionConfig struct {
	// Allow rules - patterns that grant access
	Allow []string

	// Deny rules - patterns that block access (evaluated first)
	Deny []string

	// Default behavior when no rules match
	Default PermissionDefault
}

// PermissionChecker validates operations against allow/deny rules.
type PermissionChecker struct {
	allow    []Rule
	deny     []Rule
	default_ PermissionDefault
	mu       sync.RWMutex
}

// NewPermissionChecker creates a checker from the given config. Path
// variables ($CWD, $HOME) in resource patterns are expanded once here using
// the process's current working directory and the user's home directory.
func NewPermissionChecker(config *PermissionConfig) (*PermissionChecker, error) {
	if config == nil {
		return nil, nil
	}

	cwd, _ := os.Getwd()
	if cwd != "" {
		cwd = CanonicalizePath(cwd)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		home = CanonicalizePath(home)
	}

	allow, err := compileCheckerRules(config.Allow, cwd, home, "allow")
	if err != nil {
		return nil, err
	}
	deny, err := compileCheckerRules(config.Deny, cwd, home, "deny")
	if err != nil {
		return nil, err
	}

	return &PermissionChecker{
		allow:    allow,
		deny:     deny,
		default_: config.Default,
	}, nil
}

func compileCheckerRules(patterns []string, cwd, home, kind string) ([]Rule, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	rules := make([]Rule, 0, len(patterns))
	for _, pattern := range patterns {
		rule, err := parseRuleRaw(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid %s rule %q: %w", kind, pattern, err)
		}
		if rule.Resource != "" {
			rule.setResource(expandPathVariables(rule.Resource, cwd, home))
		}
		rules = append(rules, *rule)
	}
	return rules, nil
}

type checkInputs struct {
	module      string
	category    string
	function    string
	rawResource string
	res         string
	canonRes    string
	winRootRel  string
}

func prepareCheckInputs(module, category, function, resource string) checkInputs {
	in := checkInputs{
		module:      module,
		category:    category,
		function:    function,
		rawResource: resource,
	}
	if resource == "" {
		return in
	}
	if filepath.IsAbs(resource) {
		var canon string
		if isExecPermission(module, category) {
			canon = CanonicalizeExecPath(resource)
		} else {
			canon = CanonicalizePath(resource)
		}
		in.res = canon
		in.canonRes = canon
	} else {
		in.res = resource
		in.canonRes = canonicalizeRelCheckResource(module, function, resource)
	}
	in.winRootRel = windowsRootRelativeCanon(in.canonRes)
	return in
}

func canonicalizeSQLitePath(raw string) (string, bool) {
	if raw == "" || raw == ":memory:" || strings.HasPrefix(raw, "file::memory:") || strings.Contains(raw, "mode=memory") {
		return raw, false
	}
	filePart := strings.TrimPrefix(raw, "file:")
	if q := strings.IndexByte(filePart, '?'); q != -1 {
		filePart = filePart[:q]
	}
	if filePart == "" {
		return raw, false
	}
	return CanonicalizePath(filePart), true
}

func canonicalizeRelCheckResource(module, function, resource string) string {
	if module == "fs" {
		expanded := resource
		if expanded == "~" {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				expanded = home
			}
		} else if after, ok := strings.CutPrefix(expanded, "~/"); ok {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				expanded = filepath.Join(home, after)
			}
		}
		return CanonicalizePath(expanded)
	}
	if module == "sql" {
		if rest, ok := strings.CutPrefix(resource, "sqlite:"); ok {
			if canon, changed := canonicalizeSQLitePath(rest); changed {
				return "sqlite:" + canon
			}
			return resource
		}
		if function == "sqlite" && !strings.Contains(resource, "://") {
			if canon, changed := canonicalizeSQLitePath(resource); changed {
				return canon
			}
		}
	}
	return resource
}

func isWithinCanonCwd(canonRes string) bool {
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		return false
	}
	canonCwd := CanonicalizePath(cwd)
	return canonRes == canonCwd || strings.HasPrefix(canonRes, canonCwd+string(filepath.Separator))
}

func windowsRootRelativeCanon(canonRes string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	vol := filepath.VolumeName(canonRes)
	if vol == "" {
		return ""
	}
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		return ""
	}
	if !strings.EqualFold(vol, filepath.VolumeName(CanonicalizePath(cwd))) {
		return ""
	}
	return canonRes[len(vol):]
}

func (c *PermissionChecker) matchCheckInputs(in checkInputs) (denied bool, denyRaw string, allowed bool) {
	for i := range c.deny {
		rule := &c.deny[i]
		if rule.Matches(in.module, in.category, in.function, in.canonRes) ||
			(in.canonRes != in.res && rule.Matches(in.module, in.category, in.function, in.res)) ||
			(in.winRootRel != "" && strings.HasPrefix(rule.slashPattern, "/") && rule.Matches(in.module, in.category, in.function, in.winRootRel)) {
			return true, rule.Raw, false
		}
	}

	relFallbackEligible := in.rawResource != "" && in.canonRes != in.res && !strings.HasPrefix(filepath.ToSlash(filepath.Clean(in.rawResource)), "..")
	withinCwdChecked := false
	withinCwd := false

	for i := range c.allow {
		rule := &c.allow[i]
		if rule.Matches(in.module, in.category, in.function, in.canonRes) {
			return false, "", true
		}
		if in.winRootRel != "" && strings.HasPrefix(rule.slashPattern, "/") && rule.Matches(in.module, in.category, in.function, in.winRootRel) {
			return false, "", true
		}
		if relFallbackEligible && !rule.isAbsPattern && rule.Resource != "" {
			if !withinCwdChecked {
				withinCwd = isWithinCanonCwd(in.canonRes)
				withinCwdChecked = true
			}
			if withinCwd && rule.Matches(in.module, in.category, in.function, in.res) {
				return false, "", true
			}
		}
	}

	if c.default_ == DefaultAllow {
		return false, "", true
	}
	return false, "", false
}

// Check validates if module.category.function(resource) is permitted.
func (c *PermissionChecker) Check(module, category, function, resource string) error {
	in := prepareCheckInputs(module, category, function, resource)

	c.mu.RLock()
	denied, denyRaw, allowed := c.matchCheckInputs(in)
	var allowedPatterns []string
	if !denied && !allowed {
		allowedPatterns = c.allowedPatterns()
	}
	c.mu.RUnlock()

	if denied {
		return &PermissionError{
			Module:   module,
			Category: category,
			Function: function,
			Resource: resource,
			Reason:   fmt.Sprintf("blocked by deny rule: %s", denyRaw),
			Hint:     SuggestCapabilityHint(module, category, function, resource),
		}
	}
	if allowed {
		return nil
	}

	return &PermissionError{
		Module:   module,
		Category: category,
		Function: function,
		Resource: resource,
		Reason:   "no matching allow rule",
		Allowed:  allowedPatterns,
		Suggest:  suggestProfileInputs(in),
		Hint:     SuggestCapabilityHint(module, category, function, resource),
	}
}

// allows reports whether the operation is permitted, without constructing a
// PermissionError. It is used to compute opt-up suggestions against the
// built-in ladder profiles, avoiding the recursion that calling Check would
// trigger (Check builds the suggestion, which would call Check again).
func (c *PermissionChecker) allows(module, category, function, resource string) bool {
	return c.allowsInputs(prepareCheckInputs(module, category, function, resource))
}

func (c *PermissionChecker) allowsInputs(in checkInputs) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	denied, _, allowed := c.matchCheckInputs(in)
	return !denied && allowed
}

func (c *PermissionChecker) isDenied(module, category, function, resource string) bool {
	in := prepareCheckInputs(module, category, function, resource)
	c.mu.RLock()
	defer c.mu.RUnlock()
	denied, _, _ := c.matchCheckInputs(in)
	return denied
}

// allowedPatterns returns the raw allow patterns for error messages.
func (c *PermissionChecker) allowedPatterns() []string {
	patterns := make([]string, len(c.allow))
	for i, rule := range c.allow {
		patterns[i] = rule.Raw
	}
	return patterns
}

// Check validates module.category.function(resource) against the permission
// rules stored in the thread's local storage. Returns nil if no checker is
// set (trusted mode).
//
// This is the main entry point for modules to check permissions.
func Check(thread *starlark.Thread, module, category, function, resource string) error {
	if thread == nil {
		return nil
	}

	checker, _ := thread.Local(permissionKey).(*PermissionChecker)
	if checker == nil {
		return nil
	}

	err := checker.Check(module, category, function, resource)
	// Attribute a denial to the loaded module whose code is running, if any.
	if pe, ok := errors.AsType[*PermissionError](err); ok {
		pe.Origin = attributeModule(thread)
	}
	return err
}

// attributeModule identifies the loaded module responsible for the current
// call, for denial attribution. A module's exported function executes on the
// caller's thread, so the call stack is the reliable signal: the innermost
// frame whose source file differs from the entry script belongs to a loaded
// module. The module-origin thread local is the fallback for denials raised
// while a module's top-level code runs (during load). Returns "" for calls
// made directly by the entry script.
func attributeModule(thread *starlark.Thread) string {
	if stack := thread.CallStack(); len(stack) > 0 {
		entryFile := stack[0].Pos.Filename()
		for _, s := range slices.Backward(stack) {
			f := s.Pos.Filename()
			// Skip non-file frames (builtins are "<builtin>") and the entry script.
			if !strings.HasSuffix(f, ".star") || f == entryFile {
				continue
			}
			return moduleLabelFromFile(f)
		}
	}
	origin, _ := thread.Local(moduleOriginKey).(string)
	return origin
}

// moduleLabelFromFile derives a module label from a source file path: the
// directory name for a multi-file module's main.star, otherwise the file's base
// name without the .star suffix.
func moduleLabelFromFile(path string) string {
	base := filepath.Base(path)
	if base == EntryFile {
		return filepath.Base(filepath.Dir(path))
	}
	return strings.TrimSuffix(base, ".star")
}

// SetPermissions stores the permission checker in thread.Local.
// Called by Runtime before executing each script.
func SetPermissions(thread *starlark.Thread, checker *PermissionChecker) {
	if thread != nil && checker != nil {
		thread.SetLocal(permissionKey, checker)
	}
}

// SetModuleOrigin labels a thread with the loaded module whose code it runs, so
// a denial raised on that thread can be attributed to the module. The entry
// script's thread carries no origin.
func SetModuleOrigin(thread *starlark.Thread, origin string) {
	if thread != nil && origin != "" {
		thread.SetLocal(moduleOriginKey, origin)
	}
}

// GetPermissions retrieves the permission checker from thread.Local.
func GetPermissions(thread *starlark.Thread) *PermissionChecker {
	if thread == nil {
		return nil
	}
	checker, _ := thread.Local(permissionKey).(*PermissionChecker)
	return checker
}
