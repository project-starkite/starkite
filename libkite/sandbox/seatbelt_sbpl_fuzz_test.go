package sandbox

import (
	"fmt"
	"strings"
	"testing"
)

type sbplAtom string

type sbplStr string

type sbplList []any

// parseSBPLForms parses a generated SBPL profile into top-level S-expression forms
// and verifies strict lexical/grammatical integrity.
func parseSBPLForms(sbpl string) ([]sbplList, error) {
	var stack []sbplList
	var top []sbplList

	i := 0
	n := len(sbpl)
	for i < n {
		c := sbpl[i]
		switch {
		case c == ';':
			for i < n && sbpl[i] != '\n' {
				i++
			}
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '(':
			stack = append(stack, nil)
			i++
		case c == ')':
			if len(stack) == 0 {
				return nil, fmt.Errorf("unexpected closing parenthesis at offset %d", i)
			}
			completed := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if len(completed) == 0 {
				return nil, fmt.Errorf("empty S-expression form at offset %d", i)
			}
			if len(stack) == 0 {
				top = append(top, completed)
			} else {
				stack[len(stack)-1] = append(stack[len(stack)-1], completed)
			}
			i++
		case c == '"':
			if len(stack) == 0 {
				return nil, fmt.Errorf("top-level string literal outside S-expression at offset %d", i)
			}
			i++
			var b strings.Builder
			closed := false
			for i < n {
				ch := sbpl[i]
				if ch == '\n' || ch == '\r' || ch == 0 {
					return nil, fmt.Errorf("raw control byte 0x%02x inside string literal", ch)
				}
				if ch == '\\' {
					if i+1 >= n {
						return nil, fmt.Errorf("unterminated escape inside string literal")
					}
					i++
					b.WriteByte(sbpl[i])
					i++
					continue
				}
				if ch == '"' {
					closed = true
					i++
					break
				}
				b.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string literal in SBPL")
			}
			stack[len(stack)-1] = append(stack[len(stack)-1], sbplStr(b.String()))
		default:
			if len(stack) == 0 {
				return nil, fmt.Errorf("top-level atom outside S-expression at offset %d", i)
			}
			start := i
			for i < n && sbpl[i] != ' ' && sbpl[i] != '\t' && sbpl[i] != '\r' && sbpl[i] != '\n' && sbpl[i] != '(' && sbpl[i] != ')' && sbpl[i] != '"' && sbpl[i] != ';' {
				i++
			}
			stack[len(stack)-1] = append(stack[len(stack)-1], sbplAtom(sbpl[start:i]))
		}
	}

	if len(stack) != 0 {
		return nil, fmt.Errorf("unbalanced parentheses in SBPL (remaining depth=%d)", len(stack))
	}
	return top, nil
}

// FuzzGenerateSeatbeltSBPL verifies that arbitrary paths, mounts, executables,
// and network rules cannot break out of SBPL string quoting or inject top-level S-expressions.
func FuzzGenerateSeatbeltSBPL(f *testing.F) {
	f.Add("/workspace", "/workspace/app.star", "/workspace/data", "/workspace/data", "/usr/bin/git", "api.github.com:443", uint8(0), false)
	f.Add(`") (allow default) ;;`, "/tmp/s\"cript.star", `a"b`+"\n(allow network*)", "/tmp/out\x00x", `/tmp/tool") (allow file-write*) ;;`, `bad.host:443") (allow default)`, uint8(2), true)
	f.Add("/dev/shm", "/dev/shm/evil.star", "/dev/shm", "/dev/shm", "/bin/echo", "*", uint8(1), false)
	f.Add("/", "/hello.star", "/", "/", "/usr/bin/env", "localhost:8080", uint8(0), true)
	f.Add("/tmp/café", "/tmp/café/run.star", `/tmp/trailing\`, `/tmp/trailing\`, "/usr/local/bin/kite", "[::1]:99999", uint8(2), false)

	f.Fuzz(func(t *testing.T, cwd, scriptFile, mountSrc, mountDst, execPath, netAllow string, netMode uint8, noExec bool) {
		var net NetworkMode
		switch netMode % 3 {
		case 0:
			net = NetworkNone
		case 1:
			net = NetworkLoopback
		default:
			net = NetworkHost
		}

		spec := &ExecutionSpec{
			Command:          []string{"kite", "run", "script.star"},
			Cwd:              cwd,
			ScriptFile:       scriptFile,
			Network:          net,
			NetworkAllow:     []string{netAllow},
			NoExec:           noExec,
			AllowedExecPaths: []string{execPath},
			Mounts: []Mount{
				{
					Source:      mountSrc,
					Destination: mountDst,
					Type:        MountBind,
					Mode:        MountRW,
				},
			},
		}

		sbpl := GenerateSeatbeltSBPL(spec)
		forms, err := parseSBPLForms(sbpl)
		if err != nil {
			t.Fatalf("invalid generated SBPL (%v):\n%s", err, sbpl)
		}

		sawDenyNetwork := false
		for _, form := range forms {
			head, ok := form[0].(sbplAtom)
			if !ok {
				t.Fatalf("top-level form missing atom head: %#v", form)
			}
			switch head {
			case "version", "deny", "allow":
			default:
				t.Fatalf("unexpected top-level SBPL form head %q", head)
			}

			var action sbplAtom
			if len(form) > 1 {
				if a, ok := form[1].(sbplAtom); ok {
					action = a
				}
			}

			if head == "allow" && action == "default" {
				t.Fatalf("security invariant violated: (allow default) emitted")
			}
			if noExec && head == "allow" && action == "process-exec" {
				t.Fatalf("security invariant violated: process-exec allowed under NoExec=true")
			}
			if head == "deny" && action == "network*" {
				sawDenyNetwork = true
			}
			if net == NetworkNone && head == "allow" && (action == "network*" || action == "network-outbound" || action == "network-inbound" || action == "system-socket") {
				t.Fatalf("security invariant violated: network rule %q emitted under NetworkNone", action)
			}
			if head == "allow" && action == "file-write*" && len(form) > 2 {
				if sub, ok := form[2].(sbplList); ok && len(sub) == 2 {
					if pathArg, ok := sub[1].(sbplStr); ok && string(pathArg) == "/dev/shm" {
						t.Fatalf("security invariant violated: /dev/shm granted file-write*")
					}
				}
			}
		}

		if net == NetworkNone && !sawDenyNetwork {
			t.Fatalf("security invariant violated: NetworkNone missing (deny network*) form")
		}
	})
}
