package lsp_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/M31-Labs/starlsp"

	"github.com/project-starkite/starkite/libkite/loader"
	"github.com/project-starkite/starkite/libkite/lsp"
)

type rpcMessage struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	ID     *int            `json:"id"`
}

type publishDiagnosticsParams struct {
	URI         string               `json:"uri"`
	Diagnostics []starlsp.Diagnostic `json:"diagnostics"`
}

func readRPCMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if after, ok := strings.CutPrefix(line, "Content-Length: "); ok {
			l, err := strconv.Atoi(after)
			if err != nil {
				return nil, err
			}
			length = l
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("no Content-Length header found")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func sendRPCMessage(w io.Writer, msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(data), data)
	return err
}

func collectKiteDiagnostics(t *testing.T, src string) []starlsp.Diagnostic {
	t.Helper()

	clientReader, serverWriter := io.Pipe()
	serverReader, clientWriter := io.Pipe()

	h := starlsp.Hosts(starlsp.NewVanilla(), lsp.NewHost(loader.NewDefaultRegistry))
	srv, err := starlsp.New(starlsp.Options{
		Host: h,
		In:   serverReader,
		Out:  serverWriter,
		Log:  io.Discard,
	})
	if err != nil {
		t.Fatalf("starlsp.New: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- srv.Run()
	}()

	t.Cleanup(func() {
		clientWriter.Close()
		clientReader.Close()
		serverWriter.Close()
		serverReader.Close()
	})

	reader := bufio.NewReader(clientReader)

	// 1. Initialize
	if err := sendRPCMessage(clientWriter, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	}); err != nil {
		t.Fatalf("send initialize: %v", err)
	}

	// Wait for initialize response
	for {
		msgBytes, err := readRPCMessage(reader)
		if err != nil {
			t.Fatalf("read initialize response: %v", err)
		}
		var msg rpcMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if msg.ID != nil && *msg.ID == 1 {
			break
		}
	}

	// 2. Initialized notification
	if err := sendRPCMessage(clientWriter, map[string]any{
		"jsonrpc": "2.0",
		"method":  "initialized",
		"params":  map[string]any{},
	}); err != nil {
		t.Fatalf("send initialized: %v", err)
	}

	// 3. DidOpen
	uri := "file:///test/script.star"
	if err := sendRPCMessage(clientWriter, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": "starlark",
				"version":    1,
				"text":       src,
			},
		},
	}); err != nil {
		t.Fatalf("send didOpen: %v", err)
	}

	// 4. Wait for publishDiagnostics
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("timed out waiting for publishDiagnostics")
		default:
			msgBytes, err := readRPCMessage(reader)
			if err != nil {
				t.Fatalf("read diagnostics: %v", err)
			}
			var msg rpcMessage
			if err := json.Unmarshal(msgBytes, &msg); err != nil {
				continue
			}
			if msg.Method == "textDocument/publishDiagnostics" {
				var params publishDiagnosticsParams
				if err := json.Unmarshal(msg.Params, &params); err != nil {
					t.Fatalf("unmarshal diagnostics params: %v", err)
				}
				if params.URI == uri {
					var kiteDiags []starlsp.Diagnostic
					for _, d := range params.Diagnostics {
						if d.Source == "kite" {
							kiteDiags = append(kiteDiags, d)
						}
					}
					return kiteDiags
				}
			}
		}
	}
}

func TestLinterTopLevelMain(t *testing.T) {
	src := `def main():
    pass

main()
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "skips its automatic main() invocation") {
			found = true
			if d.Severity != starlsp.SeverityHint {
				t.Errorf("expected severity Hint (4), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected top-level main() diagnostic, got %v", diags)
	}
}

func TestLinterUnassignedTryCall(t *testing.T) {
	src := `os.try_exec(["ls"])
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "result of try_ call is discarded") {
			found = true
			if d.Severity != starlsp.SeverityWarning {
				t.Errorf("expected severity Warning (2), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected discarded try_ call diagnostic, got %v", diags)
	}
}

func TestLinterAssignedUncheckedTryCall(t *testing.T) {
	src := `res = os.try_exec(["ls"])
print(res)
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "read res.ok before res.value") {
			found = true
			if d.Severity != starlsp.SeverityWarning {
				t.Errorf("expected severity Warning (2), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected unchecked try_ call diagnostic, got %v", diags)
	}
}

func TestLinterCheckedTryCallPasses(t *testing.T) {
	src := `res = os.try_exec(["ls"])
if res.ok:
    print(res.value)
`
	diags := collectKiteDiagnostics(t, src)
	for _, d := range diags {
		if strings.Contains(d.Message, "read res.ok before res.value") ||
			strings.Contains(d.Message, "result of try_ call is discarded") {
			t.Errorf("unexpected try_ diagnostic on properly checked result: %v", d)
		}
	}
}

func TestLinterDeprecatedSymbol(t *testing.T) {
	src := `os.system("echo hello")
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "is deprecated") {
			found = true
			if d.Severity != starlsp.SeverityWarning {
				t.Errorf("expected severity Warning (2), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected deprecation diagnostic, got %v", diags)
	}
}

func TestLinterSandboxPolicyHint(t *testing.T) {
	src := `os.exec(["ls"])
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "--sandbox-exec-allow") {
			found = true
			if d.Severity != starlsp.SeverityHint {
				t.Errorf("expected severity Hint (4), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected sandbox hint diagnostic, got %v", diags)
	}
}

func TestLinterLoadBareStar(t *testing.T) {
	src := `load("helper.star", "greet")
`
	diags := collectKiteDiagnostics(t, src)
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "bare .star name") {
			found = true
			if d.Severity != starlsp.SeverityError {
				t.Errorf("expected severity Error (1), got %v", d.Severity)
			}
		}
	}
	if !found {
		t.Errorf("expected bare .star diagnostic, got %v", diags)
	}
}

func TestLinterUTF16DiagnosticColumns(t *testing.T) {
	// Line 0: `msg = "🚀"; os.exec(["ls"])`
	// UTF-16 positions on line 0:
	// `msg = "` -> 7 units
	// `🚀` (U+1F680) -> 2 UTF-16 units (indices 7..8)
	// `"; ` -> 3 units (indices 9..11)
	// `os.exec(["ls"])` starts at UTF-16 char 12 and ends at UTF-16 char 27 (half-open) or inclusive? Wait: measure precisely against syntax.Span!
	// Let's also check 2 non-BMP emojis + BMP multi-byte + CRLF.
	src := "msg = \"🚀🚀\"; os.exec([\"ls\"])\r\nbmp = \"café\"; os.system(\"id\")\n"
	diags := collectKiteDiagnostics(t, src)

	var sawExec, sawDeprecated bool
	for _, d := range diags {
		if strings.Contains(d.Message, "--sandbox-exec-allow") {
			sawExec = true
			// In Starlark AST, syntax.Node.Span() reports start at 'o' of os.exec and end at ')'.
			// `msg = "🚀🚀"; ` = 7 + 2*2 + 3 = 14 UTF-16 units -> Start.Character = 14.
			// Without UTF-16 conversion, Start.Character was 12 (2 UTF-16 surrogates undercounted!).
			if d.Range.Start.Line != 0 || d.Range.Start.Character != 14 {
				t.Errorf("os.exec UTF-16 start = (%d, %d), want (0, 14)", d.Range.Start.Line, d.Range.Start.Character)
			}
			// `os.exec(["ls"])` is 15 ASCII chars long (last rune ')' at 14+14=28 or end 14+15=29).
			if d.Range.End.Line != 0 || d.Range.End.Character < 28 || d.Range.End.Character > 29 {
				t.Errorf("os.exec UTF-16 end = (%d, %d), want (0, 28..29)", d.Range.End.Line, d.Range.End.Character)
			}
		}
		if strings.Contains(d.Message, "is deprecated") {
			sawDeprecated = true
			// Line 1: `bmp = "café"; os.system("id")`
			// `bmp = "café"; ` = 14 BMP chars (é is U+00E9, 1 UTF-16 unit) -> Start.Character = 14.
			if d.Range.Start.Line != 1 || d.Range.Start.Character != 14 {
				t.Errorf("os.system UTF-16 start = (%d, %d), want (1, 14)", d.Range.Start.Line, d.Range.Start.Character)
			}
		}
	}
	if !sawExec || !sawDeprecated {
		t.Fatalf("expected both L004 os.exec and L003 os.system diagnostics, got %+v", diags)
	}
}
