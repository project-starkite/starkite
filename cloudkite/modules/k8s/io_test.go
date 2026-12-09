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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/project-starkite/starkite/libkite"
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

func TestK8sCp_PackLocalToTarNamed(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "local.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := buf.ReadFrom(pr)
		_ = pr.Close()
		done <- err
	}()
	count, nbytes, err := packLocalToTarNamed(srcFile, "renamed.txt", pw)
	_ = pw.Close()
	if err != nil || count != 1 || nbytes != 5 {
		t.Fatalf("packLocalToTarNamed failed: count=%d bytes=%d err=%v", count, nbytes, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != "renamed.txt" {
		t.Fatalf("tar header name = %q, want renamed.txt", hdr.Name)
	}
}

func TestK8sLogs_MultiPodWorkloadAndAllContainers(t *testing.T) {
	pod1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "api-1", "namespace": "default", "labels": map[string]any{"app": "api"}},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
				map[string]any{"name": "sidecar"},
			},
		},
	}}
	pod2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "api-2", "namespace": "default", "labels": map[string]any{"app": "api"}},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
	}}
	dep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "api", "namespace": "default"},
		"spec":     map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "api"}}},
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		container := r.URL.Query().Get("container")
		if container == "" {
			container = "default"
		}
		// Path: /api/v1/namespaces/default/pods/<pod>/log
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		podName := parts[len(parts)-2]
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "log:%s:%s", podName, container)
	}))
	defer srv.Close()

	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	dyn := newPhase3DynamicClient(pod1, pod2, dep)
	kc := &K8sClient{
		dynClient: dyn,
		clientset: cs,
		resolver:  NewResolver(nil),
		namespace: "default",
		restCfg:   &rest.Config{Host: srv.URL},
	}
	th := &starlark.Thread{Name: "test-multi-logs"}

	// 1. Single pod with all_containers=True -> dict {container: log}
	singleAll, err := kc.logs(th, nil, starlark.Tuple{starlark.String("api-1")}, []starlark.Tuple{
		{starlark.String("all_containers"), starlark.True},
	})
	if err != nil {
		t.Fatalf("logs(api-1, all_containers=True) failed: %v", err)
	}
	d1 := singleAll.(*starlark.Dict)
	appLog, _, _ := d1.Get(starlark.String("app"))
	sidecarLog, _, _ := d1.Get(starlark.String("sidecar"))
	if appLog != starlark.String("log:api-1:app") || sidecarLog != starlark.String("log:api-1:sidecar") {
		t.Fatalf("unexpected container logs: %v", d1)
	}

	// 2. deploy/api -> dict {pod: log}
	depLogs, err := kc.logs(th, nil, starlark.Tuple{starlark.String("deploy/api")}, nil)
	if err != nil {
		t.Fatalf("logs(deploy/api) failed: %v", err)
	}
	dd := depLogs.(*starlark.Dict)
	if dd.Len() != 2 {
		t.Fatalf("expected 2 pods for deploy/api, got %v", dd)
	}

	// 3. selector="app=api", all_containers=True -> dict {pod: {container: log}}
	selLogs, err := kc.logs(th, nil, nil, []starlark.Tuple{
		{starlark.String("selector"), starlark.String("app=api")},
		{starlark.String("all_containers"), starlark.True},
	})
	if err != nil {
		t.Fatalf("logs(selector=app=api, all_containers=True) failed: %v", err)
	}
	sd := selLogs.(*starlark.Dict)
	p1Val, ok, _ := sd.Get(starlark.String("api-1"))
	if !ok {
		t.Fatalf("missing api-1 in selector logs: %v", sd)
	}
	if sc, _, _ := p1Val.(*starlark.Dict).Get(starlark.String("sidecar")); sc != starlark.String("log:api-1:sidecar") {
		t.Fatalf("unexpected nested container log: %v", p1Val)
	}
}

func TestK8sPortForward_ResolvesServiceAndWorkloadReadyPod(t *testing.T) {
	pendingPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "web-0", "namespace": "default", "labels": map[string]any{"app": "web"}},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}},
	}}
	readyPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "web-1", "namespace": "default", "labels": map[string]any{"app": "web"}},
		"spec": map[string]any{
			"containers": []any{map[string]any{
				"name": "nginx",
				"ports": []any{
					map[string]any{"name": "http-backend", "containerPort": int64(8080)},
				},
			}},
		},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
	}}
	svc := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "web", "namespace": "default"},
		"spec": map[string]any{
			"selector": map[string]any{"app": "web"},
			"ports": []any{
				map[string]any{"name": "http", "port": int64(80), "targetPort": "http-backend"},
				map[string]any{"name": "metrics", "port": int64(9090), "targetPort": int64(9100)},
			},
		},
	}}
	dep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "default"},
		"spec":     map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
	}}

	dyn := newPhase3DynamicClient(pendingPod, readyPod)
	svcGVR, _, _ := NewResolver(nil).Resolve("service")
	_, _ = dyn.Resource(svcGVR).Namespace("default").Create(t.Context(), svc, metav1.CreateOptions{})
	depGVR, _, _ := NewResolver(nil).Resolve("deployment")
	_, _ = dyn.Resource(depGVR).Namespace("default").Create(t.Context(), dep, metav1.CreateOptions{})

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "default"}

	// Named service port -> named containerPort on Ready pod (skipping web-0)
	podName, targetPort, err := kc.resolvePortForwardTarget(t.Context(), "default", "svc/web", "", starlark.String("http"))
	if err != nil {
		t.Fatalf("resolve svc/web port=http failed: %v", err)
	}
	if podName != "web-1" || targetPort != 8080 {
		t.Fatalf("got (%q, %d), want (web-1, 8080)", podName, targetPort)
	}

	// Numeric service port -> numeric targetPort
	podName2, targetPort2, err := kc.resolvePortForwardTarget(t.Context(), "default", "web", "service", starlark.MakeInt(9090))
	if err != nil || podName2 != "web-1" || targetPort2 != 9100 {
		t.Fatalf("got (%q, %d, %v), want (web-1, 9100, nil)", podName2, targetPort2, err)
	}

	// Deployment target picks Ready pod
	podName3, targetPort3, err := kc.resolvePortForwardTarget(t.Context(), "default", "deploy/web", "", starlark.MakeInt(8080))
	if err != nil || podName3 != "web-1" || targetPort3 != 8080 {
		t.Fatalf("deploy/web got (%q, %d, %v)", podName3, targetPort3, err)
	}

	// Error when no Ready pods match
	noReadyDyn := newPhase3DynamicClient(pendingPod)
	_, _ = noReadyDyn.Resource(depGVR).Namespace("default").Create(t.Context(), dep, metav1.CreateOptions{})
	noReadyKC := &K8sClient{dynClient: noReadyDyn, resolver: NewResolver(nil), namespace: "default"}
	if _, _, err := noReadyKC.resolvePortForwardTarget(t.Context(), "default", "deploy/web", "", starlark.MakeInt(80)); err == nil || !strings.Contains(err.Error(), "no ready pods") {
		t.Fatalf("expected no ready pods error, got %v", err)
	}
}

func TestK8sExec_WebSocketFallbackAndStdin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reject WebSocket/SPDY upgrade cleanly so fallback chain triggers and returns UpgradeFailure.
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "upgrade not supported in test stub")
	}))
	defer srv.Close()

	cfg := &rest.Config{Host: srv.URL}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	kc := &K8sClient{clientset: cs, resolver: NewResolver(nil), namespace: "default", restCfg: cfg}

	reqURL := cs.CoreV1().RESTClient().Post().Resource("pods").Namespace("default").Name("p1").SubResource("exec").URL()
	exec, err := kc.newRemoteExecutor(http.MethodPost, reqURL)
	if err != nil || exec == nil {
		t.Fatalf("newRemoteExecutor failed: %v", err)
	}
	pfDialer, err := kc.newPortForwardDialer(reqURL)
	if err != nil || pfDialer == nil {
		t.Fatalf("newPortForwardDialer failed: %v", err)
	}

	th := newTestPermThread(t, "test-exec-stdin", libkite.SandboxNetPermissions())
	// Non-string stdin fails fast cleanly before network call
	if _, err := kc.execCmd(th, nil, starlark.Tuple{starlark.String("p1"), starlark.String("cat")}, []starlark.Tuple{
		{starlark.String("stdin"), starlark.MakeInt(123)},
	}); err == nil || !strings.Contains(err.Error(), "stdin must be string or bytes") {
		t.Fatalf("expected stdin type error, got %v", err)
	}
}
