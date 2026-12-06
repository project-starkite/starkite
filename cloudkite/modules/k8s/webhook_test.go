package k8s

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/starlark"
)

func writeSelfSignedCertPair(t *testing.T, certPath, keyPath, commonName string, serial int64) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}

func insecureWebhookClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, //nolint:gosec // Test server uses ephemeral self-signed certs
			},
		},
	}
}

func TestWebhookHandler_ValidateAndSingleMarshalMutation(t *testing.T) {
	mutateCalls := 0
	validateFn := starlark.NewBuiltin("validate", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		obj := args[0].(*AttrDict)
		metaVal, _ := obj.Attr("metadata")
		nameVal, _ := metaVal.(*AttrDict).Attr("name")
		allowed := nameVal.(starlark.String) != "blocked"
		res := starlark.NewDict(2)
		_ = res.SetKey(starlark.String("allowed"), starlark.Bool(allowed))
		if !allowed {
			_ = res.SetKey(starlark.String("message"), starlark.String("name blocked"))
		}
		return res, nil
	})
	mutateFn := starlark.NewBuiltin("mutate", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		mutateCalls++
		m := args[0].(*AttrDict).ToMap()
		meta := m["metadata"].(map[string]any)
		// Mutate map in-place as well as returning modified map to confirm snapshot immutability.
		labels, _ := meta["labels"].(map[string]any)
		if labels == nil {
			labels = make(map[string]any)
			meta["labels"] = labels
		}
		labels["injected"] = "yes"
		return NewAttrDict(m), nil
	})

	wh := &webhookHandler{
		validateFn: validateFn,
		mutateFn:   mutateFn,
		thread:     &starlark.Thread{Name: "webhook-test"},
	}

	// 1. Non-POST rejected.
	reqGet := httptest.NewRequest(http.MethodGet, "/admit", nil)
	recGet := httptest.NewRecorder()
	wh.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", recGet.Code)
	}

	// 2. Rejected by validate -> mutate skipped.
	denyBody := `{"request":{"uid":"u1","object":{"metadata":{"name":"blocked"}}}}`
	recDeny := httptest.NewRecorder()
	wh.ServeHTTP(recDeny, httptest.NewRequest(http.MethodPost, "/admit", strings.NewReader(denyBody)))
	if recDeny.Code != http.StatusOK {
		t.Fatalf("deny status = %d, want 200", recDeny.Code)
	}
	if mutateCalls != 0 {
		t.Fatalf("mutateCalls = %d, want 0 when validation rejects", mutateCalls)
	}

	// 3. Allowed by validate -> mutate produces valid RFC 6902 patch against original snapshot.
	allowBody := `{"request":{"uid":"u2","object":{"metadata":{"name":"web","labels":{"app":"web"}}}}}`
	recAllow := httptest.NewRecorder()
	wh.ServeHTTP(recAllow, httptest.NewRequest(http.MethodPost, "/admit", strings.NewReader(allowBody)))
	if recAllow.Code != http.StatusOK {
		t.Fatalf("allow status = %d, want 200", recAllow.Code)
	}
	if mutateCalls != 1 {
		t.Fatalf("mutateCalls = %d, want 1", mutateCalls)
	}

	var reviewResp struct {
		Response struct {
			UID       string `json:"uid"`
			Allowed   bool   `json:"allowed"`
			PatchType string `json:"patchType"`
			Patch     string `json:"patch"`
		} `json:"response"`
	}
	if err := json.Unmarshal(recAllow.Body.Bytes(), &reviewResp); err != nil {
		t.Fatalf("unmarshal response error: %v", err)
	}
	if !reviewResp.Response.Allowed || reviewResp.Response.UID != "u2" || reviewResp.Response.PatchType != "JSONPatch" {
		t.Fatalf("unexpected response: %+v", reviewResp.Response)
	}
	patchJSON, err := base64.StdEncoding.DecodeString(reviewResp.Response.Patch)
	if err != nil {
		t.Fatalf("decode base64 patch error: %v", err)
	}
	var ops []map[string]any
	if err := json.Unmarshal(patchJSON, &ops); err != nil {
		t.Fatalf("unmarshal JSON patch error: %v", err)
	}
	if len(ops) != 1 || ops[0]["op"] != "add" || ops[0]["path"] != "/metadata/labels/injected" || ops[0]["value"] != "yes" {
		t.Fatalf("unexpected JSONPatch ops: %+v", ops)
	}
}

func TestWebhookServer_MultiRouteHealthzAndReturns(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	writeSelfSignedCertPair(t, certPath, keyPath, "webhook-multi", 10)

	mod := New()
	thread := &starlark.Thread{Name: "webhook-multi-test"}
	ctx := t.Context()
	libkite.SetThreadContext(thread, ctx)

	whVal, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("port"), starlark.MakeInt(0)},
		{starlark.String("host"), starlark.String("127.0.0.1")},
		{starlark.String("tls_cert"), starlark.String(certPath)},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	})
	if err != nil {
		t.Fatalf("k8s.webhook failed: %v", err)
	}
	wh := whVal.(*K8sWebhook)

	if tryStart, err := wh.Attr("try_start"); err != nil || tryStart == nil {
		t.Fatalf("wh.Attr(try_start) = (%v, %v), want non-nil builtin", tryStart, err)
	}

	// Validate route returning raw bool
	validateBool := starlark.NewBuiltin("validate_bool", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		metaVal, _ := args[0].(*AttrDict).Attr("metadata")
		nameVal, _ := metaVal.(*AttrDict).Attr("name")
		return starlark.Bool(nameVal.(starlark.String) == "good"), nil
	})
	// Validate route returning dict with allowed + message
	validateDict := starlark.NewBuiltin("validate_dict", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		res := starlark.NewDict(2)
		_ = res.SetKey(starlark.String("allowed"), starlark.False)
		_ = res.SetKey(starlark.String("message"), starlark.String("denied by dict"))
		return res, nil
	})
	// Mutate route returning None (no patch)
	mutateNone := starlark.NewBuiltin("mutate_none", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		return starlark.None, nil
	})
	// Mutate route injecting label
	mutatePatch := starlark.NewBuiltin("mutate_patch", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		m := args[0].(*AttrDict).ToMap()
		meta := m["metadata"].(map[string]any)
		meta["labels"] = map[string]any{"mutated": "true"}
		return NewAttrDict(m), nil
	})

	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("/validate-bool"), validateBool}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("/validate-dict"), validateDict}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := wh.mutateMethod(thread, nil, starlark.Tuple{starlark.String("/mutate-none"), mutateNone}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := wh.mutateMethod(thread, nil, starlark.Tuple{starlark.String("/mutate-patch"), mutatePatch}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := wh.startMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("wh.start failed: %v", err)
	}
	defer wh.shutdownInternal(2 * time.Second)

	portVal, err := wh.portMethod(thread, nil, nil, nil)
	if err != nil {
		t.Fatalf("wh.port failed: %v", err)
	}
	portInt, _ := portVal.(starlark.Int).Int64()
	if portInt <= 0 {
		t.Fatalf("expected ephemeral bound port > 0, got %d", portInt)
	}
	baseURL := fmt.Sprintf("https://127.0.0.1:%d", portInt)
	client := insecureWebhookClient()

	// 1. /healthz GET returns 200 ok\n, POST returns 405
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(bodyBytes) != "ok\n" {
		t.Fatalf("GET /healthz = (%d, %q), want (200, \"ok\\n\")", resp.StatusCode, string(bodyBytes))
	}

	postHealth, err := client.Post(baseURL+"/healthz", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST /healthz: %v", err)
	}
	postHealth.Body.Close()
	if postHealth.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want 405", postHealth.StatusCode)
	}

	// 2. Bool validation route: True and False
	postReview := func(path, name, uid string) map[string]any {
		payload := fmt.Sprintf(`{"request":{"uid":%q,"object":{"metadata":{"name":%q}}}}`, uid, name)
		r, err := client.Post(baseURL+path, "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("POST %s status = %d", path, r.StatusCode)
		}
		var out struct {
			Response map[string]any `json:"response"`
		}
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s response: %v", path, err)
		}
		return out.Response
	}

	if r := postReview("/validate-bool", "good", "b1"); r["allowed"] != true {
		t.Fatalf("/validate-bool good = %+v, want allowed=true", r)
	}
	if r := postReview("/validate-bool", "bad", "b2"); r["allowed"] != false {
		t.Fatalf("/validate-bool bad = %+v, want allowed=false", r)
	}

	// 3. Dict validation route
	if r := postReview("/validate-dict", "any", "d1"); r["allowed"] != false || r["status"].(map[string]any)["message"] != "denied by dict" {
		t.Fatalf("/validate-dict = %+v", r)
	}

	// 4. Mutate returning None -> allowed=true, no patchType
	if r := postReview("/mutate-none", "any", "m1"); r["allowed"] != true || r["patchType"] != nil {
		t.Fatalf("/mutate-none = %+v, want allowed=true with no patchType", r)
	}

	// 5. Mutate returning modified dict -> JSONPatch
	rPatch := postReview("/mutate-patch", "any", "m2")
	if rPatch["allowed"] != true || rPatch["patchType"] != "JSONPatch" || rPatch["patch"] == "" {
		t.Fatalf("/mutate-patch = %+v", rPatch)
	}

	// Shutdown cleanly and idempotently
	if _, err := wh.shutdownMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("wh.shutdown 1: %v", err)
	}
	if _, err := wh.shutdownMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("wh.shutdown 2: %v", err)
	}
}

func TestWebhookServer_TLSHotReload(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	writeSelfSignedCertPair(t, certPath, keyPath, "webhook-v1", 101)

	mod := New()
	thread := &starlark.Thread{Name: "webhook-tls-reload"}
	ctx := t.Context()
	libkite.SetThreadContext(thread, ctx)

	whVal, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("port"), starlark.MakeInt(0)},
		{starlark.String("host"), starlark.String("127.0.0.1")},
		{starlark.String("tls_cert"), starlark.String(certPath)},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	})
	if err != nil {
		t.Fatal(err)
	}
	wh := whVal.(*K8sWebhook)
	_, err = wh.validateMethod(thread, nil, starlark.Tuple{
		starlark.String("/validate"),
		starlark.NewBuiltin("ok", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			return starlark.True, nil
		}),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wh.startMethod(thread, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	defer wh.shutdownInternal(2 * time.Second)

	portVal, _ := wh.portMethod(thread, nil, nil, nil)
	url := fmt.Sprintf("https://127.0.0.1:%d/healthz", portVal.(starlark.Int))
	client := insecureWebhookClient()

	resp1, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET 1: %v", err)
	}
	resp1.Body.Close()
	if got := resp1.TLS.PeerCertificates[0].Subject.CommonName; got != "webhook-v1" {
		t.Fatalf("initial cert CN = %q, want webhook-v1", got)
	}

	// Rotate certificate files on disk without restarting server.
	writeSelfSignedCertPair(t, certPath, keyPath, "webhook-v2", 202)

	resp2, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET 2 after rotation: %v", err)
	}
	resp2.Body.Close()
	leaf := resp2.TLS.PeerCertificates[0]
	if leaf.Subject.CommonName != "webhook-v2" || leaf.SerialNumber.Int64() != 202 {
		t.Fatalf("rotated cert = (%q, serial %v), want (webhook-v2, 202)", leaf.Subject.CommonName, leaf.SerialNumber)
	}
}

func TestWebhookServer_ValidationAndPermissions(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	writeSelfSignedCertPair(t, certPath, keyPath, "webhook-perm", 1)

	mod := New()
	thread := &starlark.Thread{Name: "webhook-validation"}
	noop := starlark.NewBuiltin("noop", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
		return starlark.True, nil
	})

	// Constructor validation
	if _, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("tls_cert"), starlark.String("")},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	}); err == nil {
		t.Fatal("expected error for empty tls_cert")
	}
	if _, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("port"), starlark.MakeInt(70000)},
		{starlark.String("tls_cert"), starlark.String(certPath)},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	}); err == nil {
		t.Fatal("expected error for out-of-range port")
	}

	whVal, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("port"), starlark.MakeInt(0)},
		{starlark.String("host"), starlark.String("127.0.0.1")},
		{starlark.String("tls_cert"), starlark.String(certPath)},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	})
	if err != nil {
		t.Fatal(err)
	}
	wh := whVal.(*K8sWebhook)

	// Start with zero routes fails
	if _, err := wh.startMethod(thread, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "at least one route") {
		t.Fatalf("expected zero-routes start error, got %v", err)
	}

	// Invalid paths and non-callables fail
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String(""), noop}, nil); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("no-slash"), noop}, nil); err == nil {
		t.Fatal("expected error for non-/ path")
	}
	if _, err := wh.mutateMethod(thread, nil, starlark.Tuple{starlark.String("/healthz"), noop}, nil); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("expected reserved /healthz error, got %v", err)
	}
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("/bad"), starlark.String("not-fn")}, nil); err == nil {
		t.Fatal("expected error for non-callable fn")
	}

	// Duplicate path across validate/mutate fails
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("/apps"), noop}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := wh.mutateMethod(thread, nil, starlark.Tuple{starlark.String("/apps"), noop}, nil); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate route error, got %v", err)
	}
	if _, err := wh.shutdownMethod(thread, nil, nil, []starlark.Tuple{{starlark.String("timeout"), starlark.String("0s")}}); err == nil {
		t.Fatal("expected error for non-positive shutdown timeout")
	}

	// Permission gates on start/serve: missing http.server, missing fs.read
	noHTTP, _ := libkite.NewPermissionChecker(&libkite.PermissionConfig{Default: libkite.DefaultDeny})
	permThread := &starlark.Thread{Name: "perm-deny"}
	libkite.SetPermissions(permThread, noHTTP)
	if _, err := wh.startMethod(permThread, nil, nil, nil); err == nil || !libkite.IsPermissionError(err) || !strings.Contains(err.Error(), "http.server") {
		t.Fatalf("expected http.server permission error, got %v", err)
	}

	onlyHTTP, _ := libkite.NewPermissionChecker(&libkite.PermissionConfig{
		Allow:   []string{"http.server"},
		Default: libkite.DefaultDeny,
	})
	libkite.SetPermissions(permThread, onlyHTTP)
	if _, err := wh.startMethod(permThread, nil, nil, nil); err == nil || !libkite.IsPermissionError(err) || !strings.Contains(err.Error(), "fs.read") {
		t.Fatalf("expected fs.read permission error for tls_cert, got %v", err)
	}

	// Frozen rejects mutation
	wh.Freeze()
	if _, err := wh.validateMethod(thread, nil, starlark.Tuple{starlark.String("/after-freeze"), noop}, nil); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("expected frozen error, got %v", err)
	}

	// serve() respects thread context cancellation cleanly (zero leaked goroutines)
	wh2Val, err := mod.webhookBuiltin(thread, nil, nil, []starlark.Tuple{
		{starlark.String("port"), starlark.MakeInt(0)},
		{starlark.String("host"), starlark.String("127.0.0.1")},
		{starlark.String("tls_cert"), starlark.String(certPath)},
		{starlark.String("tls_key"), starlark.String(keyPath)},
	})
	if err != nil {
		t.Fatal(err)
	}
	wh2 := wh2Val.(*K8sWebhook)
	if _, err := wh2.validateMethod(thread, nil, starlark.Tuple{starlark.String("/v"), noop}, nil); err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(context.Background())
	serveThread := &starlark.Thread{Name: "serve-cancel"}
	libkite.SetThreadContext(serveThread, serveCtx)

	doneCh := make(chan error, 1)
	go func() {
		_, err := wh2.serveMethod(serveThread, nil, nil, nil)
		doneCh <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-doneCh; err != nil {
		t.Fatalf("wh.serve on canceled ctx returned error: %v", err)
	}
}
