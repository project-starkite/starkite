package k8s

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

func TestSplitPodPath_WindowsDrivesUNCAndPodNames(t *testing.T) {
	tests := []struct {
		input      string
		wantPod    string
		wantRemote string
		wantIsPod  bool
	}{
		{`C:\dir\file.txt`, "", "", false},
		{`c:/dir/file.txt`, "", "", false},
		{`D:relative.txt`, "", "", false},
		{`\\fileserver\share\app.yaml`, "", "", false},
		{`./foo:bar/baz.txt`, "", "", false},
		{`dir\file:with:colon.txt`, "", "", false},
		{``, "", "", false},
		{`web-0:/etc/hosts`, "web-0", "/etc/hosts", true},
		{`api-pod:var/log/app.log`, "api-pod", "var/log/app.log", true},
	}

	for _, tc := range tests {
		pod, remote, ok := splitPodPath(tc.input)
		if ok != tc.wantIsPod || pod != tc.wantPod || remote != tc.wantRemote {
			t.Errorf("splitPodPath(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.input, pod, remote, ok, tc.wantPod, tc.wantRemote, tc.wantIsPod)
		}
	}
}

func TestK8sCp_PodPrefixMismatchAndDryRun(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "app.conf")
	if err := os.WriteFile(srcFile, []byte("port=8080\n"), 0644); err != nil {
		t.Fatal(err)
	}

	kc := &K8sClient{
		namespace: "default",
		config:    &libkite.ModuleConfig{DryRun: true},
	}
	th := newTestPermThread(t, "test-cp", libkite.AllowAllPermissions())

	// Mismatched source pod prefix fails fast
	_, err := kc.cp(th, nil, starlark.Tuple{
		starlark.String("pod-a"),
		starlark.String("pod-b:/etc/hosts"),
		starlark.String(filepath.Join(tmpDir, "hosts")),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "does not match target pod") {
		t.Fatalf("expected pod prefix mismatch error, got %v", err)
	}

	// Mismatched destination pod prefix fails fast
	_, err = kc.cp(th, nil, starlark.Tuple{
		starlark.String("pod-a"),
		starlark.String(srcFile),
		starlark.String("pod-b:/etc/app.conf"),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "does not match target pod") {
		t.Fatalf("expected dst pod prefix mismatch error, got %v", err)
	}

	// Valid upload dry-run returns structured cp report
	res, err := kc.cp(th, nil, starlark.Tuple{
		starlark.String("pod-a"),
		starlark.String(srcFile),
		starlark.String("pod-a:/etc/app.conf"),
	}, nil)
	if err != nil {
		t.Fatalf("dry-run upload failed: %v", err)
	}
	st := res.(*starlarkstruct.Struct)
	if structAttr(t, st, "direction") != starlark.String("to_pod") || structAttr(t, st, "dry_run") != starlark.True {
		t.Fatalf("unexpected dry-run cp struct: %v", st)
	}
}

func TestK8sCp_SingleFileVsDirectoryTar(t *testing.T) {
	tmpDir := t.TempDir()

	// Single-file extraction directly onto dst file path (not dir/<name>)
	var singleTar bytes.Buffer
	tw := tar.NewWriter(&singleTar)
	payload := []byte("single-payload\n")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "hosts",
		Mode:     0644,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(payload)
	_ = tw.Close()

	directDst := filepath.Join(tmpDir, "downloaded.txt")
	count, nbytes, err := extractTarToLocalWithMode(bytes.NewReader(singleTar.Bytes()), directDst, true)
	if err != nil {
		t.Fatalf("extractTarToLocalWithMode(single file) failed: %v", err)
	}
	if count != 1 || nbytes != int64(len(payload)) {
		t.Fatalf("count=%d bytes=%d, want 1, %d", count, nbytes, len(payload))
	}
	got, err := os.ReadFile(directDst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("direct file content = %q (%v), want %q", got, err, payload)
	}

	// Multi-entry archive onto single file path fails cleanly
	var multiTar bytes.Buffer
	tw2 := tar.NewWriter(&multiTar)
	_ = tw2.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0644, Size: 1, Typeflag: tar.TypeReg})
	_, _ = tw2.Write([]byte("a"))
	_ = tw2.WriteHeader(&tar.Header{Name: "b.txt", Mode: 0644, Size: 1, Typeflag: tar.TypeReg})
	_, _ = tw2.Write([]byte("b"))
	_ = tw2.Close()

	multiDst := filepath.Join(tmpDir, "multi-single-target.txt")
	if _, _, err := extractTarToLocalWithMode(bytes.NewReader(multiTar.Bytes()), multiDst, true); err == nil || !strings.Contains(err.Error(), "multiple tar entries") {
		t.Fatalf("expected multi-entry error on single-file destination, got %v", err)
	}
}
