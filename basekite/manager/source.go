package manager

import (
	"strings"

	"github.com/project-starkite/starkite/libkite"
)

// ParseSource parses a module source string into repository and version.
// Supports formats:
//   - github.com/user/repo
//   - github.com/user/repo@v1.0.0
//   - https://user@github.com/user/repo@v1.0.0
//   - ssh://git@github.com/user/repo@main
//   - git@github.com:user/repo.git
func ParseSource(source string) (repo, version string) {
	// A version delimiter '@' always appears after the last path separator (and
	// after ':' for SCP-style user@host:org/repo), never in URL/SSH userinfo.
	lastSep := max(strings.LastIndex(source, "/"), strings.LastIndex(source, ":"))
	if idx := strings.LastIndex(source, "@"); idx > 0 && idx > lastSep && idx < len(source)-1 {
		return source[:idx], source[idx+1:]
	}

	return source, ""
}

// InferModuleName extracts the repository name (the last path segment) from a
// repository URL, with no assumption about the git host.
func InferModuleName(repo string) string {
	_, name := InferNamespaceName(repo)
	return name
}

// InferNamespaceName extracts (org, repo) from a repository reference of any
// git host. The org becomes the fallback namespace when the module's manifest
// does not declare one. Either value may be empty if it cannot be determined.
//
// Handled forms (host-agnostic):
//
//	https://host/org/repo(.git)
//	ssh://host/org/repo
//	git@host:org/repo(.git)
//	file:///path/to/repo  -> ("", repo)
//	/local/path/to/repo   -> ("", repo)
func InferNamespaceName(repo string) (namespace, name string) {
	repo = strings.TrimSuffix(repo, ".git")

	// scp-like: git@host:org/repo
	if strings.HasPrefix(repo, "git@") {
		if _, rest, ok := strings.Cut(repo, ":"); ok {
			repo = rest // "org/repo"
		}
	} else {
		// Strip a scheme if present.
		if _, rest, ok := strings.Cut(repo, "://"); ok {
			repo = rest // "host/org/repo" or "/path/to/repo"
		}
	}

	segs := splitNonEmpty(repo, "/")
	switch {
	case len(segs) >= 3:
		// host / org / repo  (drop the host)
		return segs[len(segs)-2], segs[len(segs)-1]
	case len(segs) == 2:
		// org / repo
		return segs[0], segs[1]
	case len(segs) == 1:
		return "", segs[0]
	default:
		return "", ""
	}
}

// splitNonEmpty splits s on sep and drops empty fields.
func splitNonEmpty(s, sep string) []string {
	var out []string
	for p := range strings.SplitSeq(s, sep) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// IsLocalPath reports whether source refers to a local filesystem path.
func IsLocalPath(source string) bool {
	return isLocalPath(source)
}

// isLocalPath returns true if source looks like a local filesystem path.
func isLocalPath(source string) bool {
	if libkite.IsPathRef(source) {
		return true
	}
	// Home directory expansion
	return source == "~" || strings.HasPrefix(source, "~/") || strings.HasPrefix(source, "~\\")
}
