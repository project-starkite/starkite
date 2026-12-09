package libkite

import (
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
)

// AllowAllPermissions returns a config that grants every gated operation.
func AllowAllPermissions() *PermissionConfig {
	return &PermissionConfig{
		Allow:   []string{"*.*"},
		Default: DefaultAllow,
	}
}

// DenyAllPermissions returns a config that denies every gated operation.
// Pure utility modules (strings, json, yaml, …) bypass the permission system,
// so they remain available; any module that calls Check (fs, os, http, ssh,
// k8s, mcp, io) is blocked.
func DenyAllPermissions() *PermissionConfig {
	return &PermissionConfig{
		Default: DefaultDeny,
	}
}

// AllowPermissions creates a permissive config with specific denials.
// This is easier than listing everything you want to allow.
func AllowPermissions(deny ...string) *PermissionConfig {
	return &PermissionConfig{
		Allow:   []string{"*.*"},
		Deny:    deny,
		Default: DefaultAllow,
	}
}

// The five built-in profiles form a strict capability ladder; each is a
// superset of the one below. All use DefaultDeny (allow-list semantics) — a
// capability is granted only if it appears in the allow set.

// sandboxPathRules are the capabilities granted at Level 1 (sandbox-path):
// workspace filesystem read/write/delete, interactive prompt, environment read,
// and local SQLite databases under $CWD.
var sandboxPathRules = []string{
	"fs.read($CWD/**)",
	"fs.write($CWD/**)",
	"fs.delete($CWD/**)",
	"os.env",
	"io.prompt",
	"sql.open(sqlite:$CWD/**)",
	"sql.open(sqlite::memory:)",
}

// sandboxExecRules are the capabilities added at Level 2 (sandbox-exec):
// process and shell execution.
var sandboxExecRules = []string{
	"os.exec",
	"os.shell",
}

// sandboxNetRules are the capabilities added at Level 3 (sandbox-net):
// outbound/inbound HTTP, SSH, networked SQL drivers, Kubernetes, MCP, and containers.
var sandboxNetRules = []string{
	"http.client",
	"http.server",
	"ssh.connect",
	"ssh.transfer",
	"sql.open(postgres:**)",
	"sql.open(mysql:**)",
	"k8s.read",
	"k8s.write",
	"k8s.exec",
	"k8s.config",
	// Note: k8s.admin is intentionally excluded here so sandbox-net grants never unlock
	// privileged node escape or credential minting without explicit --sandbox-call-allow=k8s.admin.
	"mcp.client",
	"mcp.server",
	"containers.*",
}

// SandboxPathPermissions returns the Level 1 sandbox-path profile.
func SandboxPathPermissions() *PermissionConfig {
	return &PermissionConfig{Allow: slices.Clone(sandboxPathRules), Default: DefaultDeny}
}

// SandboxExecPermissions returns the Level 2 sandbox-exec profile.
func SandboxExecPermissions() *PermissionConfig {
	return &PermissionConfig{Allow: slices.Concat(sandboxPathRules, sandboxExecRules), Default: DefaultDeny}
}

// SandboxNetPermissions returns the Level 3 sandbox-net profile.
func SandboxNetPermissions() *PermissionConfig {
	return &PermissionConfig{Allow: slices.Concat(sandboxPathRules, sandboxExecRules, sandboxNetRules), Default: DefaultDeny}
}

func normalizeRulePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	slashed := filepath.ToSlash(p)
	switch {
	case slashed == "~" || slashed == "~/":
		p = "$HOME"
	case strings.HasPrefix(slashed, "~/"):
		p = "$HOME/" + slashed[2:]
	case slashed == "." || slashed == "./":
		p = "$CWD"
	case strings.HasPrefix(slashed, "./"):
		p = "$CWD/" + slashed[2:]
	case !strings.HasPrefix(slashed, "/") && !strings.HasPrefix(slashed, "$CWD") && !strings.HasPrefix(slashed, "$HOME") && !filepath.IsAbs(p) && filepath.VolumeName(p) == "" && !isWindowsDriveAbs(slashed):
		p = "$CWD/" + filepath.ToSlash(filepath.Clean(slashed))
	}
	if p != "/" && !(len(p) == 3 && isWindowsDriveAbs(p)) {
		p = strings.TrimRight(p, "/")
	}
	return p
}

func appendPathReadRules(rules []string, p string) []string {
	if p == "/" {
		return append(rules, "fs.read(/**)", "sql.open(sqlite:/**)")
	}
	return append(rules,
		fmt.Sprintf("fs.read(%s/**)", p),
		fmt.Sprintf("fs.read(%s)", p),
		fmt.Sprintf("sql.open(sqlite:%s/**)", p),
	)
}

// PathReadRules generates fs.read and sqlite read rules for the provided paths.
func PathReadRules(paths []string) []string {
	var rules []string
	for _, raw := range paths {
		if p := normalizeRulePath(raw); p != "" {
			rules = appendPathReadRules(rules, p)
		}
	}
	return rules
}

// PathWriteRules generates fs.read, fs.write, fs.delete, and sqlite rules for the provided paths.
func PathWriteRules(paths []string) []string {
	var rules []string
	for _, raw := range paths {
		p := normalizeRulePath(raw)
		if p == "" {
			continue
		}
		rules = appendPathReadRules(rules, p)
		if p == "/" {
			rules = append(rules, "fs.write(/**)", "fs.delete(/**)")
		} else {
			rules = append(rules,
				fmt.Sprintf("fs.write(%s/**)", p),
				fmt.Sprintf("fs.write(%s)", p),
				fmt.Sprintf("fs.delete(%s/**)", p),
				fmt.Sprintf("fs.delete(%s)", p),
			)
		}
		rules = append(rules, "sql.open(sqlite::memory:)")
	}
	return rules
}

func execRules(bins []string) []string {
	var rules []string
	for _, b := range bins {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		if b == "*" {
			rules = append(rules, "os.exec", "os.shell")
			continue
		}
		rules = append(rules, fmt.Sprintf("os.exec(%s)", b))
		if !strings.HasPrefix(b, "/") && !strings.HasPrefix(b, ".") && !strings.HasPrefix(b, "$") {
			rules = append(rules, fmt.Sprintf("os.exec(/**/%s)", b))
		}
	}
	return rules
}

// ExecAllowRules generates os.exec and os.shell allow rules for the given binaries.
func ExecAllowRules(bins []string) []string {
	return execRules(bins)
}

// ExecDenyRules generates os.exec and os.shell deny rules for the given binaries.
func ExecDenyRules(bins []string) []string {
	return execRules(bins)
}

// SynthesizeNetworkRules compiles network endpoint specifications into Starlark call permission rules.
func SynthesizeNetworkRules(endpoints []string) []string {
	var rules []string
	// Note: k8s.admin is intentionally not synthesized from --sandbox-net-allow endpoints;
	// operators must authorize k8s.admin explicitly via --sandbox-call-allow=k8s.admin or unconfined.
	emitHTTP := func(scheme, host, port string) {
		if port == "" {
			rules = append(rules,
				fmt.Sprintf("http.client(%s://%s/*)", scheme, host),
				fmt.Sprintf("http.client(%s://%s/**)", scheme, host),
				fmt.Sprintf("mcp.client(%s://%s/*)", scheme, host),
				fmt.Sprintf("mcp.client(%s://%s/**)", scheme, host),
				fmt.Sprintf("k8s.config(%s://%s/**)", scheme, host),
				fmt.Sprintf("k8s.read(%s://%s/**)", scheme, host),
				fmt.Sprintf("k8s.write(%s://%s/**)", scheme, host),
				fmt.Sprintf("k8s.exec(%s://%s/**)", scheme, host),
			)
			return
		}
		rules = append(rules,
			fmt.Sprintf("http.client(%s://%s:%s/*)", scheme, host, port),
			fmt.Sprintf("http.client(%s://%s:%s/**)", scheme, host, port),
			fmt.Sprintf("mcp.client(%s://%s:%s/*)", scheme, host, port),
			fmt.Sprintf("mcp.client(%s://%s:%s/**)", scheme, host, port),
			fmt.Sprintf("k8s.config(%s://%s:%s/**)", scheme, host, port),
			fmt.Sprintf("k8s.read(%s://%s:%s/**)", scheme, host, port),
			fmt.Sprintf("k8s.write(%s://%s:%s/**)", scheme, host, port),
			fmt.Sprintf("k8s.exec(%s://%s:%s/**)", scheme, host, port),
		)
	}
	emitPeer := func(host, port string) {
		rules = append(rules,
			fmt.Sprintf("ssh.connect(%s:%s)", host, port),
			fmt.Sprintf("ssh.transfer(%s:%s)", host, port),
			fmt.Sprintf("ssh.connect(exec:%s:**)", host),
			fmt.Sprintf("ssh.connect(config,copy_id,check_authorized_key,scan_host_keys,find_known_hosts,remove_known_host,add_known_host:%s)", host),
			fmt.Sprintf("ssh.transfer(upload,download:%s:**)", host),
			fmt.Sprintf("sql.open(postgres://*@%s:%s/*)", host, port),
			fmt.Sprintf("sql.open(postgres://%s:%s/*)", host, port),
			fmt.Sprintf("sql.open(mysql://*@%s:%s/*)", host, port),
			fmt.Sprintf("sql.open(mysql://%s:%s/*)", host, port),
		)
	}

	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		if ep == "*" {
			return slices.Clone(sandboxNetRules)
		}

		host, port, hasPort := SplitEndpointHostPort(ep)
		bracketHost := host
		if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
			bracketHost = "[" + host + "]"
		}

		if !hasPort {
			emitHTTP("https", host, "")
			emitHTTP("http", host, "")
			emitHTTP("https", host, "443")
			emitHTTP("http", host, "80")
			if bracketHost != host {
				emitHTTP("https", bracketHost, "")
				emitHTTP("http", bracketHost, "")
				emitHTTP("https", bracketHost, "443")
				emitHTTP("http", bracketHost, "80")
			}
			rules = append(rules,
				fmt.Sprintf("ssh.connect(%s:22)", host),
				fmt.Sprintf("ssh.connect(%s)", host),
				fmt.Sprintf("ssh.connect(exec:%s:**)", host),
				fmt.Sprintf("ssh.connect(config,copy_id,check_authorized_key,scan_host_keys,find_known_hosts,remove_known_host,add_known_host:%s)", host),
				fmt.Sprintf("ssh.transfer(%s:22)", host),
				fmt.Sprintf("ssh.transfer(%s)", host),
				fmt.Sprintf("ssh.transfer(upload,download:%s:**)", host),
				fmt.Sprintf("sql.open(postgres://*@%s:5432/*)", host),
				fmt.Sprintf("sql.open(postgres://%s:5432/*)", host),
				fmt.Sprintf("sql.open(mysql://*@%s:3306/*)", host),
				fmt.Sprintf("sql.open(mysql://%s:3306/*)", host),
			)
			if bracketHost != host {
				emitPeer(bracketHost, "22")
				rules = append(rules,
					fmt.Sprintf("ssh.connect(%s)", bracketHost),
					fmt.Sprintf("ssh.connect(exec:%s:**)", bracketHost),
					fmt.Sprintf("ssh.connect(config,copy_id,check_authorized_key,scan_host_keys,find_known_hosts,remove_known_host,add_known_host:%s)", bracketHost),
					fmt.Sprintf("ssh.transfer(%s)", bracketHost),
					fmt.Sprintf("ssh.transfer(upload,download:%s:**)", bracketHost),
					fmt.Sprintf("sql.open(postgres://*@%s:5432/*)", bracketHost),
					fmt.Sprintf("sql.open(postgres://%s:5432/*)", bracketHost),
					fmt.Sprintf("sql.open(mysql://*@%s:3306/*)", bracketHost),
					fmt.Sprintf("sql.open(mysql://%s:3306/*)", bracketHost),
				)
			}
		} else {
			switch port {
			case "443":
				emitHTTP("https", host, "")
				emitHTTP("https", host, "443")
				if bracketHost != host {
					emitHTTP("https", bracketHost, "")
					emitHTTP("https", bracketHost, "443")
				}
			case "80":
				emitHTTP("http", host, "")
				emitHTTP("http", host, "80")
				if bracketHost != host {
					emitHTTP("http", bracketHost, "")
					emitHTTP("http", bracketHost, "80")
				}
			default:
				emitHTTP("http", host, port)
				emitHTTP("https", host, port)
				if bracketHost != host {
					emitHTTP("http", bracketHost, port)
					emitHTTP("https", bracketHost, port)
				}
			}
			emitPeer(host, port)
			if bracketHost != host {
				emitPeer(bracketHost, port)
			}
		}
	}
	return rules
}

// SplitEndpointHostPort separates an endpoint string into host and port parts.
func SplitEndpointHostPort(ep string) (string, string, bool) {
	if strings.HasPrefix(ep, "[") {
		idx := strings.LastIndex(ep, "]")
		if idx != -1 && idx < len(ep)-1 && ep[idx+1] == ':' {
			return ep[1:idx], ep[idx+2:], true
		}
		return strings.Trim(ep, "[]"), "", false
	}
	if strings.Contains(ep, "/") {
		// CIDR with optional port: 10.0.0.0/16:443
		if idx := strings.LastIndex(ep, ":"); idx != -1 && idx > strings.LastIndex(ep, "/") {
			return ep[:idx], ep[idx+1:], true
		}
		return ep, "", false
	}
	if strings.Count(ep, ":") > 1 && net.ParseIP(ep) != nil {
		return ep, "", false
	}
	if idx := strings.LastIndex(ep, ":"); idx != -1 {
		return ep[:idx], ep[idx+1:], true
	}
	return ep, "", false
}

// NetworkAllowRules returns the network capability rules for the given mode and allowed endpoints.
func NetworkAllowRules(mode string, allowEndpoints []string) []string {
	if mode == "none" && len(allowEndpoints) == 0 {
		return nil
	}
	if mode == "loopback" && len(allowEndpoints) == 0 {
		return []string{
			"http.client(http://localhost*)",
			"http.client(http://127.0.0.1*)",
			"http.client(http://[::1]*)",
			"http.server",
		}
	}
	if len(allowEndpoints) > 0 {
		if slices.Contains(allowEndpoints, "*") {
			return slices.Clone(sandboxNetRules)
		}
		return SynthesizeNetworkRules(allowEndpoints)
	}
	if mode == "host" {
		return slices.Clone(sandboxNetRules)
	}
	return nil
}
