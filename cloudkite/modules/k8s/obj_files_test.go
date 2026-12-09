package k8s

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

func dictLookupString(t *testing.T, d *starlark.Dict, key string) (string, bool) {
	t.Helper()
	val, found, err := d.Get(starlark.String(key))
	if err != nil {
		t.Fatalf("dict.Get(%q) error: %v", key, err)
	}
	if !found {
		return "", false
	}
	s, ok := starlark.AsString(val)
	if !ok {
		t.Fatalf("expected string value for key %q, got %s", key, val.Type())
	}
	return s, true
}

func TestK8sObjFiles_ConfigMap_UTF8_Binary_EnvFile_And_Merge(t *testing.T) {
	dir := t.TempDir()
	allowedDir := filepath.Join(dir, "allowed")
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	txtPath := filepath.Join(allowedDir, "app.conf")
	if err := os.WriteFile(txtPath, []byte("port=8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binBytes := []byte{0xff, 0xfe, 0x00, 0x01, 0x80}
	binPath := filepath.Join(allowedDir, "blob.bin")
	if err := os.WriteFile(binPath, binBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(allowedDir, "app.env")
	if err := os.WriteFile(envPath, []byte("# comment\n\nLOG_LEVEL=debug\nGREETING=\"hello world\"\nSINGLE='quoted'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	deniedPath := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(deniedPath, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	th := newTestPermThread(t, "test-cm-files", &libkite.PermissionConfig{
		Allow: []string{fmt.Sprintf("fs.read(%s/**)", libkite.CanonicalizePath(allowedDir))},
	})
	cmFn := makeObjConstructor("config_map", configMapSchema)

	fromFiles := starlark.NewDict(2)
	_ = fromFiles.SetKey(starlark.String("app.conf"), starlark.String(txtPath))
	_ = fromFiles.SetKey(starlark.String("blob.bin"), starlark.String(binPath))

	explicitData := starlark.NewDict(2)
	_ = explicitData.SetKey(starlark.String("LOG_LEVEL"), starlark.String("info"))
	_ = explicitData.SetKey(starlark.String("EXTRA"), starlark.String("yes"))

	resVal, err := starlark.Call(th, cmFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("app-cfg")},
		{starlark.String("from_files"), fromFiles},
		{starlark.String("from_env_file"), starlark.String(envPath)},
		{starlark.String("data"), explicitData},
	})
	if err != nil {
		t.Fatalf("config_map file helpers failed: %v", err)
	}
	kr := resVal.(*KubeResource)
	dataAttr, err := kr.Attr("data")
	if err != nil {
		t.Fatal(err)
	}
	dataDict := dataAttr.(*starlark.Dict)

	if got, ok := dictLookupString(t, dataDict, "app.conf"); !ok || got != "port=8080\n" {
		t.Fatalf("expected UTF-8 file in data, got %q (ok=%v)", got, ok)
	}
	if got, ok := dictLookupString(t, dataDict, "GREETING"); !ok || got != "hello world" {
		t.Fatalf("expected unquoted env var GREETING, got %q (ok=%v)", got, ok)
	}
	if got, ok := dictLookupString(t, dataDict, "SINGLE"); !ok || got != "quoted" {
		t.Fatalf("expected single-quoted env var SINGLE, got %q (ok=%v)", got, ok)
	}
	// Explicit data= overrides file-derived key while preserving other keys
	if got, ok := dictLookupString(t, dataDict, "LOG_LEVEL"); !ok || got != "info" {
		t.Fatalf("expected explicit data override LOG_LEVEL=info, got %q (ok=%v)", got, ok)
	}
	if got, ok := dictLookupString(t, dataDict, "EXTRA"); !ok || got != "yes" {
		t.Fatalf("expected EXTRA=yes preserved, got %q (ok=%v)", got, ok)
	}

	binAttr, err := kr.Attr("binary_data")
	if err != nil {
		t.Fatal(err)
	}
	binDict := binAttr.(*starlark.Dict)
	gotBinB64, ok := dictLookupString(t, binDict, "blob.bin")
	if !ok || gotBinB64 != base64.StdEncoding.EncodeToString(binBytes) {
		t.Fatalf("expected non-UTF-8 file in binaryData as base64, got %q (ok=%v)", gotBinB64, ok)
	}

	// Verify ToDict emits "binaryData" for Kubernetes JSON
	fullDict := kr.ToDict()
	if _, hasBinaryData, _ := fullDict.Get(starlark.String("binaryData")); !hasBinaryData {
		t.Fatalf("expected serialized ConfigMap dict to contain binaryData, got %v", fullDict)
	}

	// Malformed env file returns explicit line error
	badEnv := filepath.Join(allowedDir, "bad.env")
	if err := os.WriteFile(badEnv, []byte("VALID=1\nNO_EQUALS_HERE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := starlark.Call(th, cmFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("bad-env")},
		{starlark.String("from_env_file"), starlark.String(badEnv)},
	}); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("expected line 2 parse error on malformed env file, got: %v", err)
	}

	// Negative fs.read permission check outside ReadAllow
	denyMap := starlark.NewDict(1)
	_ = denyMap.SetKey(starlark.String("blocked"), starlark.String(deniedPath))
	if _, err := starlark.Call(th, cmFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("blocked-cm")},
		{starlark.String("from_files"), denyMap},
	}); err == nil {
		t.Fatal("expected fs.read permission denial for unauthorized from_files path")
	}
	if _, err := starlark.Call(th, cmFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("blocked-env")},
		{starlark.String("from_env_file"), starlark.String(deniedPath)},
	}); err == nil {
		t.Fatal("expected fs.read permission denial for unauthorized from_env_file path")
	}
}

func TestK8sObjFiles_Secret_Files_EnvFile_And_TLS(t *testing.T) {
	dir := t.TempDir()
	allowedDir := filepath.Join(dir, "creds")
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	certBytes := []byte("-----BEGIN CERTIFICATE-----\nCERTDATA\n-----END CERTIFICATE-----\n")
	keyBytes := []byte("-----BEGIN PRIVATE KEY-----\nKEYDATA\n-----END PRIVATE KEY-----\n")
	certPath := filepath.Join(allowedDir, "tls.crt")
	keyPath := filepath.Join(allowedDir, "tls.key")
	tokenPath := filepath.Join(allowedDir, "api.token")
	envPath := filepath.Join(allowedDir, "db.env")

	if err := os.WriteFile(certPath, certBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, []byte("s3cr3t-tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, []byte("DB_PASS=hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	deniedKey := filepath.Join(dir, "outside.key")
	if err := os.WriteFile(deniedKey, []byte("forbidden"), 0o600); err != nil {
		t.Fatal(err)
	}

	th := newTestPermThread(t, "test-sec-files", &libkite.PermissionConfig{
		Allow: []string{fmt.Sprintf("fs.read(%s/**)", libkite.CanonicalizePath(allowedDir))},
	})
	secFn := makeObjConstructor("secret", secretSchema)

	// 1. from_files + from_env_file encode base64 into Secret.data
	fromFiles := starlark.NewDict(1)
	_ = fromFiles.SetKey(starlark.String("token"), starlark.String(tokenPath))

	resVal, err := starlark.Call(th, secFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("app-sec")},
		{starlark.String("from_files"), fromFiles},
		{starlark.String("from_env_file"), starlark.String(envPath)},
	})
	if err != nil {
		t.Fatalf("secret file helpers failed: %v", err)
	}
	secData := resVal.(*KubeResource).data["data"].(map[string]any)
	if secData["token"] != base64.StdEncoding.EncodeToString([]byte("s3cr3t-tok")) {
		t.Fatalf("expected base64 encoded token, got %v", secData["token"])
	}
	if secData["DB_PASS"] != base64.StdEncoding.EncodeToString([]byte("hunter2")) {
		t.Fatalf("expected base64 encoded DB_PASS, got %v", secData["DB_PASS"])
	}

	// 2. tls={"cert": ..., "key": ...} -> kubernetes.io/tls + tls.crt/tls.key base64
	tlsDict := starlark.NewDict(2)
	_ = tlsDict.SetKey(starlark.String("cert"), starlark.String(certPath))
	_ = tlsDict.SetKey(starlark.String("key"), starlark.String(keyPath))

	tlsVal, err := starlark.Call(th, secFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("ingress-tls")},
		{starlark.String("tls"), tlsDict},
	})
	if err != nil {
		t.Fatalf("secret tls failed: %v", err)
	}
	tlsKr := tlsVal.(*KubeResource)
	if tlsKr.data["type"] != "kubernetes.io/tls" {
		t.Fatalf("expected secret type kubernetes.io/tls, got %v", tlsKr.data["type"])
	}
	tlsData := tlsKr.data["data"].(map[string]any)
	if tlsData["tls.crt"] != base64.StdEncoding.EncodeToString(certBytes) ||
		tlsData["tls.key"] != base64.StdEncoding.EncodeToString(keyBytes) {
		t.Fatalf("unexpected tls.crt/tls.key payload: %+v", tlsData)
	}

	// 3. Invalid tls dict & unauthorized fs.read rejection
	badTLS := starlark.NewDict(1)
	_ = badTLS.SetKey(starlark.String("cert"), starlark.String(certPath))
	if _, err := starlark.Call(th, secFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("bad-tls")},
		{starlark.String("tls"), badTLS},
	}); err == nil {
		t.Fatal("expected error when tls dict misses key")
	}

	deniedTLS := starlark.NewDict(2)
	_ = deniedTLS.SetKey(starlark.String("cert"), starlark.String(certPath))
	_ = deniedTLS.SetKey(starlark.String("key"), starlark.String(deniedKey))
	if _, err := starlark.Call(th, secFn, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("blocked-tls")},
		{starlark.String("tls"), deniedTLS},
	}); err == nil {
		t.Fatal("expected fs.read permission denial for unauthorized tls key path")
	}
}
