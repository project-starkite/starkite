package libkite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
)

type ladderEntry struct {
	name    string
	checker *PermissionChecker
}

var (
	suggestCacheMu      sync.RWMutex
	suggestCacheCwd     string
	suggestCacheEntries []ladderEntry
)

func getSuggestLadder() []ladderEntry {
	cwd, _ := os.Getwd()

	suggestCacheMu.RLock()
	if len(suggestCacheEntries) > 0 && suggestCacheCwd == cwd {
		entries := suggestCacheEntries
		suggestCacheMu.RUnlock()
		return entries
	}
	suggestCacheMu.RUnlock()

	profiles := []struct {
		name string
		cfg  *PermissionConfig
	}{
		{"sandbox-path", SandboxPathPermissions()},
		{"sandbox-exec", SandboxExecPermissions()},
		{"sandbox-net", SandboxNetPermissions()},
		{"unconfined", AllowAllPermissions()},
	}

	built := make([]ladderEntry, 0, len(profiles))
	for _, p := range profiles {
		if c, err := NewPermissionChecker(p.cfg); err == nil {
			built = append(built, ladderEntry{name: p.name, checker: c})
		}
	}

	suggestCacheMu.Lock()
	suggestCacheCwd = cwd
	suggestCacheEntries = built
	suggestCacheMu.Unlock()

	return built
}

func suggestProfile(module, category, function, resource string) string {
	return suggestProfileInputs(prepareCheckInputs(module, category, function, resource))
}

// suggestProfileInputs returns the lowest built-in profile on the capability
// ladder that would grant pre-canonicalized checkInputs.
func suggestProfileInputs(in checkInputs) string {
	for _, entry := range getSuggestLadder() {
		if entry.checker.allowsInputs(in) {
			return entry.name
		}
	}
	return "unconfined"
}

// SuggestCapabilityHint returns an actionable remediation hint naming the exact
// CLI flag and config.yaml directive required to authorize a denied capability.
func SuggestCapabilityHint(module, category, function, resource string) string {
	switch module {
	case "fs":
		target := suggestPathForResource(resource)
		if category == "read" {
			return fmt.Sprintf("pass --sandbox-path-read=%s on CLI, or add %q to sandbox.<profile>.paths.read in config.yaml", target, target)
		}
		return fmt.Sprintf("pass --sandbox-path-write=%s on CLI, or add %q to sandbox.<profile>.paths.write in config.yaml", target, target)

	case "sql":
		if rest, ok := strings.CutPrefix(resource, "sqlite:"); ok {
			if rest == ":memory:" || rest == "" {
				return "pass --sandbox-path-write=. on CLI, or add \".\" to sandbox.<profile>.paths.write in config.yaml"
			}
			target := suggestPathForResource(rest)
			return fmt.Sprintf("pass --sandbox-path-write=%s on CLI, or add %q to sandbox.<profile>.paths.write in config.yaml", target, target)
		}
		if isEndpointResource(resource) {
			endpoint := suggestEndpoint(resource)
			if endpoint != "" && endpoint != "*" {
				return fmt.Sprintf("pass --sandbox-net-allow=%s on CLI, or add %q to sandbox.<profile>.network.allow in config.yaml", endpoint, endpoint)
			}
		}
		return "pass --sandbox-net-allow on CLI, or set sandbox.<profile>.network.mode: host in config.yaml"

	case "os":
		if category == "exec" || category == "shell" {
			if category == "shell" || function == "shell" || function == "sh" ||
				function == "bash" || function == "zsh" || function == "cmdexe" ||
				function == "powershell" || resource == "" || resource == "*" {
				return "pass --sandbox-exec-allow=* on CLI, or add \"*\" to sandbox.<profile>.exec.allow in config.yaml"
			}
			bin := suggestExecBinary(resource)
			return fmt.Sprintf("pass --sandbox-exec-allow=%s on CLI, or add %q to sandbox.<profile>.exec.allow in config.yaml", bin, bin)
		}
		callTarget := module + "." + category
		return fmt.Sprintf("pass --sandbox-call-allow=%s on CLI, or add %q to sandbox.<profile>.calls.allow in config.yaml", callTarget, callTarget)

	case "k8s":
		if category == "admin" {
			return "pass --sandbox-call-allow=k8s.admin on CLI, or add \"k8s.admin\" to sandbox.<profile>.calls.allow in config.yaml"
		}
		if isEndpointResource(resource) {
			endpoint := suggestEndpoint(resource)
			if endpoint != "" && endpoint != "*" {
				return fmt.Sprintf("pass --sandbox-net-allow=%s on CLI, or add %q to sandbox.<profile>.network.allow in config.yaml", endpoint, endpoint)
			}
		}
		if category == "exec" {
			return "pass --sandbox-call-allow=k8s.exec (or --sandbox-net-allow=*) on CLI, or set sandbox.<profile>.network.mode: host in config.yaml"
		}
		return "pass --sandbox-net-allow on CLI, or set sandbox.<profile>.network.mode: host in config.yaml"

	case "http", "ssh", "mcp", "containers", "net":
		if isEndpointResource(resource) {
			endpoint := suggestEndpoint(resource)
			if endpoint != "" && endpoint != "*" {
				return fmt.Sprintf("pass --sandbox-net-allow=%s on CLI, or add %q to sandbox.<profile>.network.allow in config.yaml", endpoint, endpoint)
			}
		}
		return "pass --sandbox-net-allow on CLI, or set sandbox.<profile>.network.mode: host in config.yaml"

	default:
		callTarget := module + "." + category
		if category == "" {
			callTarget = module + ".*"
		}
		return fmt.Sprintf("pass --sandbox-call-allow=%s on CLI, or add %q to sandbox.<profile>.calls.allow in config.yaml", callTarget, callTarget)
	}
}

// suggestPathForResource normalizes a denied file/directory resource into a
// concise CLI path argument ("." when inside $CWD, or the cleaned path outside).
func suggestPathForResource(resource string) string {
	r := strings.TrimSpace(resource)
	if r == "" || r == "." || r == "./" || r == "$CWD" || strings.HasPrefix(r, "$CWD/") {
		return "."
	}
	if !filepath.IsAbs(r) && !strings.HasPrefix(r, "/") && !strings.HasPrefix(r, "$HOME") && !strings.HasPrefix(r, "~") && filepath.VolumeName(r) == "" {
		cleanRel := filepath.ToSlash(filepath.Clean(r))
		if cleanRel == "." || !strings.HasPrefix(cleanRel, "..") {
			return "."
		}
	}
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		cleanCwd := filepath.ToSlash(filepath.Clean(cwd))
		canonCwd := filepath.ToSlash(CanonicalizePath(cwd))
		cleanRes := filepath.ToSlash(filepath.Clean(r))
		canonRes := filepath.ToSlash(CanonicalizePath(r))
		if strings.EqualFold(cleanRes, cleanCwd) || strings.HasPrefix(strings.ToLower(cleanRes), strings.ToLower(cleanCwd)+"/") ||
			strings.EqualFold(canonRes, canonCwd) || strings.HasPrefix(strings.ToLower(canonRes), strings.ToLower(canonCwd)+"/") {
			return "."
		}
	}
	return filepath.ToSlash(filepath.Clean(r))
}

// suggestExecBinary extracts a clean binary name from an exec resource string.
func suggestExecBinary(resource string) string {
	r := strings.TrimSpace(resource)
	if r == "" || r == "*" {
		return "*"
	}
	if strings.HasPrefix(r, `"`) {
		if end := strings.Index(r[1:], `"`); end != -1 {
			r = r[1 : end+1]
		}
	} else if strings.ContainsRune(r, filepath.Separator) || strings.ContainsRune(r, '/') {
		if !fileExists(r) {
			lower := strings.ToLower(r)
			for _, ext := range []string{".exe ", ".cmd ", ".bat ", ".ps1 "} {
				if idx := strings.Index(lower, ext); idx != -1 {
					r = r[:idx+len(ext)-1]
					break
				}
			}
			if !fileExists(r) {
				fields := strings.Fields(r)
				for i := len(fields) - 1; i >= 1; i-- {
					cand := strings.Join(fields[:i], " ")
					if fileExists(cand) {
						r = cand
						break
					}
				}
			}
		}
	} else {
		fields := strings.Fields(r)
		if len(fields) > 0 {
			r = fields[0]
		}
	}
	base := filepath.Base(filepath.ToSlash(r))
	if base == "" || base == "." || base == "/" {
		return "*"
	}
	return trimWindowsExecExt(base)
}

func trimWindowsExecExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1", ".com"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

// FormatEnvScrubbedDiagnostic formats a debug warning when a script requests an
// environment variable via os.env() that exists on the host but was scrubbed by
// zero-trust environment sanitization.
func FormatEnvScrubbedDiagnostic(varName string) string {
	return fmt.Sprintf(
		"[DEBUG] env %q requested by script is present on host but scrubbed by sandbox.\n  Hint: pass --env %s on CLI, or declare \"%s:\" in sandbox.<profile>.env in config.yaml",
		varName, varName, varName,
	)
}

// WrapOSPermissionError inspects an OS/syscall error and, if it represents a
// kernel-level permission or socket denial (EACCES, EPERM, os.ErrPermission, or Win32/Winsock equivalents),
// appends an actionable remediation hint for the corresponding module capability.
func WrapOSPermissionError(module, category, resource string, err error) error {
	if err == nil {
		return nil
	}
	if IsPermissionError(err) {
		return err
	}
	isPerm := errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.EPERM)
	if !isPerm && runtime.GOOS == "windows" {
		isPerm = errors.Is(err, syscall.Errno(5)) || // ERROR_ACCESS_DENIED
			errors.Is(err, syscall.Errno(1314)) || // ERROR_PRIVILEGE_NOT_HELD
			errors.Is(err, syscall.Errno(1816)) || // ERROR_NOT_ENOUGH_QUOTA
			errors.Is(err, syscall.Errno(10013)) // WSAEACCES
	}
	if !isPerm {
		lower := strings.ToLower(err.Error())
		isPerm = strings.Contains(lower, "operation not permitted") ||
			strings.Contains(lower, "permission denied") ||
			strings.Contains(lower, "access is denied") ||
			strings.Contains(lower, "a required privilege is not held") ||
			strings.Contains(lower, "forbidden by its access permissions") ||
			strings.Contains(lower, "unauthorizedaccessexception")
	}
	if !isPerm {
		return err
	}
	if strings.Contains(err.Error(), "Hint:") {
		return err
	}
	hint := SuggestCapabilityHint(module, category, "", resource)
	return fmt.Errorf("%w\n  Hint: %s", err, hint)
}

func isEndpointResource(resource string) bool {
	res := strings.TrimSpace(resource)
	if res == "" || res == "*" {
		return false
	}
	return strings.Contains(res, ".") || strings.Contains(res, ":") || strings.Contains(res, "/") || strings.HasPrefix(strings.ToLower(res), "localhost")
}

// suggestEndpoint extracts a clean host:port or host endpoint from a network resource URI or connection string.
func suggestEndpoint(resource string) string {
	res := strings.TrimSpace(resource)
	if res == "" || res == "*" {
		return "*"
	}
	if idx := strings.Index(res, "://"); idx != -1 {
		res = res[idx+3:]
	}
	if idx := strings.IndexAny(res, "/?#"); idx != -1 {
		res = res[:idx]
	}
	if idx := strings.LastIndex(res, "@"); idx != -1 {
		res = res[idx+1:]
	}
	res = strings.TrimSpace(res)
	if res == "" {
		return "*"
	}
	return res
}
