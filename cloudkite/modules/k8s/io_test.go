package k8s

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.starlark.net/starlark"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestLogs_LimitBytesDefaultZeroAndNegative(t *testing.T) {
	var mu sync.Mutex
	var seenLimits []string
	payload := strings.Repeat("logline\n", 16) // 128 bytes

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenLimits = append(seenLimits, r.URL.Query().Get("limitBytes"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, payload)
	}))
	defer srv.Close()

	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatalf("NewForConfig error: %v", err)
	}

	kc := &K8sClient{
		clientset: cs,
		namespace: "default",
		restCfg:   &rest.Config{Host: srv.URL},
	}
	thread := &starlark.Thread{Name: "test-logs"}

	// Negative limit_bytes must error before making any request.
	if _, err := kc.logs(thread, nil, starlark.Tuple{starlark.String("web")}, []starlark.Tuple{
		{starlark.String("limit_bytes"), starlark.MakeInt(-1)},
	}); err == nil || !strings.Contains(err.Error(), "limit_bytes must be >= 0") {
		t.Fatalf("expected limit_bytes >= 0 error, got %v", err)
	}

	// Omitted limit_bytes defaults to defaultLogLimitBytes (10 MiB).
	gotDefault, err := kc.logs(thread, nil, starlark.Tuple{starlark.String("web")}, nil)
	if err != nil {
		t.Fatalf("default logs error: %v", err)
	}
	if string(gotDefault.(starlark.String)) != payload {
		t.Fatalf("default logs len = %d, want %d", len(string(gotDefault.(starlark.String))), len(payload))
	}

	// Explicit limit_bytes=0 disables both query limitBytes and client truncation.
	gotZero, err := kc.logs(thread, nil, starlark.Tuple{starlark.String("web")}, []starlark.Tuple{
		{starlark.String("limit_bytes"), starlark.MakeInt(0)},
	})
	if err != nil {
		t.Fatalf("limit_bytes=0 logs error: %v", err)
	}
	if string(gotZero.(starlark.String)) != payload {
		t.Fatalf("limit_bytes=0 logs truncated: got %d bytes, want %d", len(string(gotZero.(starlark.String))), len(payload))
	}

	// Small explicit positive limit_bytes truncates client stream even if server ignores query param.
	gotCapped, err := kc.logs(thread, nil, starlark.Tuple{starlark.String("web")}, []starlark.Tuple{
		{starlark.String("limit_bytes"), starlark.MakeInt(10)},
	})
	if err != nil {
		t.Fatalf("limit_bytes=10 logs error: %v", err)
	}
	if s := string(gotCapped.(starlark.String)); s != payload[:10] {
		t.Fatalf("limit_bytes=10 = %q, want %q", s, payload[:10])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenLimits) != 3 {
		t.Fatalf("expected 3 HTTP log calls, got %d (%v)", len(seenLimits), seenLimits)
	}
	if seenLimits[0] != fmt.Sprintf("%d", defaultLogLimitBytes) {
		t.Fatalf("default limitBytes query param = %q, want %d", seenLimits[0], defaultLogLimitBytes)
	}
	if seenLimits[1] != "" {
		t.Fatalf("limit_bytes=0 should omit limitBytes query param, got %q", seenLimits[1])
	}
	if seenLimits[2] != "10" {
		t.Fatalf("limit_bytes=10 query param = %q, want 10", seenLimits[2])
	}
}

func TestStreamLogLines_LongEmptyPartialStopAndError(t *testing.T) {
	thread := &starlark.Thread{Name: "stream-logs"}

	longLine := strings.Repeat("x", 100*1024)
	input := strings.NewReader(longLine + "\n\npartial-last")

	var lines []string
	collectFn := starlark.NewBuiltin("collect", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		s, _ := starlark.AsString(args[0])
		lines = append(lines, s)
		return starlark.True, nil
	})

	count, err := streamLogLines(thread, input, collectFn)
	if err != nil {
		t.Fatalf("streamLogLines error: %v", err)
	}
	if count != 3 || len(lines) != 3 {
		t.Fatalf("count=%d lines=%d, want 3", count, len(lines))
	}
	if lines[0] != longLine || lines[1] != "" || lines[2] != "partial-last" {
		t.Fatalf("unexpected lines: lens=[%d,%d,%q]", len(lines[0]), len(lines[1]), lines[2])
	}

	// Stop when handler returns False.
	var stoppedLines []string
	stopFn := starlark.NewBuiltin("stop", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		s, _ := starlark.AsString(args[0])
		stoppedLines = append(stoppedLines, s)
		return starlark.False, nil
	})
	count, err = streamLogLines(thread, strings.NewReader("a\nb\n"), stopFn)
	if err != nil || count != 1 || len(stoppedLines) != 1 || stoppedLines[0] != "a" {
		t.Fatalf("early stop failed: count=%d err=%v lines=%v", count, err, stoppedLines)
	}

	// Handler error on trailing partial line must propagate.
	errFn := starlark.NewBuiltin("fail", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		return nil, errors.New("boom")
	})
	if _, err := streamLogLines(thread, strings.NewReader("trailing"), errFn); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected trailing handler error to propagate, got %v", err)
	}
}

func TestExtractFromTarStream_PaddingAndEarlyError(t *testing.T) {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	content := []byte("hello from pod\n")
	if err := tw.WriteHeader(&tar.Header{
		Name: "hello.txt",
		Mode: 0644,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	// Append extra trailing zero padding beyond the standard 1024-byte trailer.
	tarBuf.Write(make([]byte, 2048))

	dst := t.TempDir()
	files, totalBytes, err := extractFromTarStream(func(stdout io.Writer) error {
		_, writeErr := io.Copy(stdout, bytes.NewReader(tarBuf.Bytes()))
		return writeErr
	}, dst)
	if err != nil {
		t.Fatalf("extractFromTarStream failed: %v", err)
	}
	if files != 1 || totalBytes != int64(len(content)) {
		t.Fatalf("files=%d totalBytes=%d, want 1, %d", files, totalBytes, len(content))
	}
	got, err := os.ReadFile(filepath.Join(dst, "hello.txt"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("extracted content = %q (%v), want %q", got, err, content)
	}

	// Verify tar-slip extraction error propagates without deadlocking writer.
	var badBuf bytes.Buffer
	badTW := tar.NewWriter(&badBuf)
	if err := badTW.WriteHeader(&tar.Header{
		Name: "../escape.txt",
		Mode: 0644,
		Size: 3,
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = badTW.Write([]byte("bad"))
	_ = badTW.Close()
	badBuf.Write(make([]byte, 4096))

	_, _, err = extractFromTarStream(func(stdout io.Writer) error {
		_, writeErr := io.Copy(stdout, bytes.NewReader(badBuf.Bytes()))
		return writeErr
	}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "insecure path") {
		t.Fatalf("expected insecure path error, got %v", err)
	}
}
