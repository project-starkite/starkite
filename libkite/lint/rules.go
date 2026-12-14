package lint

import (
	"fmt"
	"path"
	"strings"
)

const (
	CodeTopLevelMain     = "L001" // Explicit top-level main() call
	CodeUncheckedTry     = "L002" // Unchecked try_ Result
	CodeDeprecatedSymbol = "L003" // Deprecated function or module member
	CodeSandboxPolicy    = "L004" // Operation requiring explicit sandbox allowance
	CodeUnresolvedLoad   = "L005" // Unresolved Starlark load() import
)

// DeprecatedSymbols maps qualified deprecated API names to modern alternatives.
var DeprecatedSymbols = map[string]string{
	"os.system":          "use os.exec instead (or os.sh().exec)",
	"fs.read_file":       "use fs.read_text or fs.path.read_text instead",
	"fs.write_file":      "use fs.write_text or fs.path.write_text instead",
	"http.request":       "use http.get, http.post, or http.url instead",
	"k8s.apply_file":     "use k8s.apply instead",
	"k8s.control":        "use k8s.controller instead",
	"k8s.debug":          "use k8s.debug_pod or k8s.debug_node instead",
	"strings.split":      "use Starlark native string method s.split(sep) instead",
	"strings.has_prefix": "use Starlark native string method s.startswith(prefix) instead",
	"strings.has_suffix": "use Starlark native string method s.endswith(suffix) instead",
	"strings.trim_space": "use Starlark native string method s.strip() instead",
	"strings.join":       "use Starlark native string method sep.join(list) instead",
	"strings.replace":    "use Starlark native string method s.replace(old, new) instead",
	"strings.contains":   "use 'sub in s' operator or s.find() instead",
	"strings.to_lower":   "use Starlark native string method s.lower() instead",
	"strings.to_upper":   "use Starlark native string method s.upper() instead",
}

// SensitivePaths identifies filesystem locations outside standard user workspaces.
var SensitivePaths = []string{
	"/etc", "/usr", "/bin", "/sbin", "/lib", "/var/run", "/root",
	"C:\\Windows", "C:\\Program Files", "C:\\Program Files (x86)",
}

type sensitivePathEntry struct {
	exact  string
	prefix string
}

var normalizedSensitivePaths = func() []sensitivePathEntry {
	out := make([]sensitivePathEntry, 0, len(SensitivePaths))
	for _, sp := range SensitivePaths {
		spClean := strings.ToLower(path.Clean(strings.ReplaceAll(sp, "\\", "/")))
		out = append(out, sensitivePathEntry{
			exact:  spClean,
			prefix: spClean + "/",
		})
	}
	return out
}()

// IsSensitivePath reports whether a file path targets sensitive system locations.
func IsSensitivePath(p string) bool {
	clean := strings.ToLower(path.Clean(strings.ReplaceAll(p, "\\", "/")))
	for _, sp := range normalizedSensitivePaths {
		if clean == sp.exact || strings.HasPrefix(clean, sp.prefix) {
			return true
		}
	}
	return false
}

// DeprecatedMessage returns the deprecation warning message for a member.
func DeprecatedMessage(owner, member string) (string, bool) {
	key := member
	if owner != "" {
		key = owner + "." + member
	}
	if alt, ok := DeprecatedSymbols[key]; ok {
		return fmt.Sprintf("%q is deprecated: %s", key, alt), true
	}
	return "", false
}
