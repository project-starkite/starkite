package k8s

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	gohttp "net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	jsonpatch "gomodules.xyz/jsonpatch/v2"

	"github.com/project-starkite/starkite/libkite"
)

var (
	_ starlark.Value    = (*K8sWebhook)(nil)
	_ starlark.HasAttrs = (*K8sWebhook)(nil)
)

var webhookMethods = []string{
	"validate",
	"mutate",
	"serve",
	"start",
	"shutdown",
	"port",
}

type webhookRoute struct {
	validateFn starlark.Callable
	mutateFn   starlark.Callable
}

// K8sWebhook implements a composable multi-route TLS admission webhook server
// with built-in /healthz probing and live X.509 certificate hot-reloading.
type K8sWebhook struct {
	port    int
	host    string
	tlsCert string
	tlsKey  string

	mu        sync.Mutex
	frozen    atomic.Bool
	running   bool
	boundPort int
	routes    map[string]*webhookRoute
	server    *gohttp.Server
	done      chan struct{}
}

func (w *K8sWebhook) String() string        { return "<k8s.webhook>" }
func (w *K8sWebhook) Type() string          { return "k8s.webhook" }
func (w *K8sWebhook) Freeze()               { w.frozen.Store(true) }
func (w *K8sWebhook) Truth() starlark.Bool  { return starlark.True }
func (w *K8sWebhook) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: k8s.webhook") }

func (w *K8sWebhook) resolveMethod(name string) *starlark.Builtin {
	switch name {
	case "validate":
		return starlark.NewBuiltin("k8s.webhook.validate", w.validateMethod)
	case "mutate":
		return starlark.NewBuiltin("k8s.webhook.mutate", w.mutateMethod)
	case "serve":
		return starlark.NewBuiltin("k8s.webhook.serve", w.serveMethod)
	case "start":
		return starlark.NewBuiltin("k8s.webhook.start", w.startMethod)
	case "shutdown":
		return starlark.NewBuiltin("k8s.webhook.shutdown", w.shutdownMethod)
	case "port":
		return starlark.NewBuiltin("k8s.webhook.port", w.portMethod)
	default:
		return nil
	}
}

func (w *K8sWebhook) Attr(name string) (starlark.Value, error) {
	if val, handled, err := libkite.TryAttr("k8s.webhook", name, w.resolveMethod); handled {
		return val, err
	}
	if b := w.resolveMethod(name); b != nil {
		return b, nil
	}
	return nil, nil
}

func (w *K8sWebhook) AttrNames() []string {
	return libkite.AttrNamesWithTry(nil, webhookMethods)
}

// webhookBuiltin creates a composable multi-route TLS admission webhook server.
// Signature: k8s.webhook(port=9443, host="", tls_cert="", tls_key="")
func (m *Module) webhookBuiltin(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Port    int    `name:"port"`
		Host    string `name:"host"`
		TLSCert string `name:"tls_cert" required:"true"`
		TLSKey  string `name:"tls_key" required:"true"`
	}
	p.Port = 9443
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.webhook: %w", err)
	}
	if p.Port < 0 || p.Port > 65535 {
		return nil, fmt.Errorf("k8s.webhook: port must be between 0 and 65535, got %d", p.Port)
	}
	if p.TLSCert == "" {
		return nil, fmt.Errorf("k8s.webhook: tls_cert must not be empty")
	}
	if p.TLSKey == "" {
		return nil, fmt.Errorf("k8s.webhook: tls_key must not be empty")
	}

	return &K8sWebhook{
		port:    p.Port,
		host:    p.Host,
		tlsCert: p.TLSCert,
		tlsKey:  p.TLSKey,
		routes:  make(map[string]*webhookRoute),
	}, nil
}

func (w *K8sWebhook) ensureMutable(method string) error {
	if w.frozen.Load() {
		return fmt.Errorf("k8s.webhook.%s: cannot mutate frozen webhook server", method)
	}
	if w.running {
		return fmt.Errorf("k8s.webhook.%s: cannot mutate running webhook server", method)
	}
	return nil
}

func (w *K8sWebhook) registerRoute(method string, isValidate bool, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var path string
	var rawFn starlark.Value
	if err := starlark.UnpackArgs("k8s.webhook."+method, args, kwargs, "path", &path, "fn", &rawFn); err != nil {
		return nil, err
	}
	cb, ok := rawFn.(starlark.Callable)
	if !ok {
		return nil, fmt.Errorf("k8s.webhook.%s: fn must be callable, got %s", method, rawFn.Type())
	}
	if path == "" {
		return nil, fmt.Errorf("k8s.webhook.%s: path must not be empty", method)
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("k8s.webhook.%s: path %q must start with '/'", method, path)
	}
	if path == "/healthz" {
		return nil, fmt.Errorf("k8s.webhook.%s: path \"/healthz\" is reserved", method)
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ensureMutable(method); err != nil {
		return nil, err
	}
	if w.routes == nil {
		w.routes = make(map[string]*webhookRoute)
	}
	if _, exists := w.routes[path]; exists {
		return nil, fmt.Errorf("k8s.webhook.%s: duplicate route path %q", method, path)
	}

	rt := &webhookRoute{}
	if isValidate {
		rt.validateFn = cb
	} else {
		rt.mutateFn = cb
	}
	w.routes[path] = rt
	return starlark.None, nil
}

func (w *K8sWebhook) validateMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return w.registerRoute("validate", true, args, kwargs)
}

func (w *K8sWebhook) mutateMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return w.registerRoute("mutate", false, args, kwargs)
}

func (w *K8sWebhook) startMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.webhook.start", args, kwargs); err != nil {
		return nil, err
	}
	if _, err := w.startInternal(thread, "start"); err != nil {
		return nil, err
	}
	return starlark.None, nil
}

func (w *K8sWebhook) serveMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.webhook.serve", args, kwargs); err != nil {
		return nil, err
	}
	done, err := w.startInternal(thread, "serve")
	if err != nil {
		return nil, err
	}

	rt := libkite.GetRuntime(thread)
	var registeredInterrupt, registeredTerminated bool
	if rt != nil {
		defaultStop := starlark.NewBuiltin("k8s.webhook.default_stop", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			w.shutdownInternal(5 * time.Second)
			return starlark.None, nil
		})
		if !rt.HasSignalHandler("interrupt") {
			rt.RegisterSignalHandler("interrupt", defaultStop)
			registeredInterrupt = true
		}
		if !rt.HasSignalHandler("terminated") {
			rt.RegisterSignalHandler("terminated", defaultStop)
			registeredTerminated = true
		}
		defer func() {
			if registeredInterrupt {
				rt.UnregisterSignalHandler("interrupt")
			}
			if registeredTerminated {
				rt.UnregisterSignalHandler("terminated")
			}
		}()
	}

	ctx := libkite.ThreadContext(thread)
	select {
	case <-done:
	case <-ctx.Done():
		w.shutdownInternal(5 * time.Second)
	}
	return starlark.None, nil
}

func (w *K8sWebhook) shutdownMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var timeoutStr string
	if err := starlark.UnpackArgs("k8s.webhook.shutdown", args, kwargs, "timeout?", &timeoutStr); err != nil {
		return nil, err
	}
	timeout := 5 * time.Second
	if timeoutStr != "" {
		d, err := libkite.ParseDuration(timeoutStr, "k8s.webhook.shutdown", "timeout")
		if err != nil {
			return nil, err
		}
		if d <= 0 {
			return nil, fmt.Errorf("k8s.webhook.shutdown: timeout must be positive, got %s", timeoutStr)
		}
		timeout = d
	}
	w.shutdownInternal(timeout)
	return starlark.None, nil
}

func (w *K8sWebhook) portMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.webhook.port", args, kwargs); err != nil {
		return nil, err
	}
	w.mu.Lock()
	p := w.port
	if w.running && w.boundPort > 0 {
		p = w.boundPort
	}
	w.mu.Unlock()
	return starlark.MakeInt(p), nil
}

func (w *K8sWebhook) startInternal(thread *starlark.Thread, caller string) (chan struct{}, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.running {
		return nil, fmt.Errorf("k8s.webhook.%s: server is already running", caller)
	}
	if w.tlsCert == "" || w.tlsKey == "" {
		return nil, fmt.Errorf("k8s.webhook.%s: tls_cert and tls_key are required", caller)
	}
	if len(w.routes) == 0 {
		return nil, fmt.Errorf("k8s.webhook.%s: at least one route required (validate or mutate)", caller)
	}

	bindAddr := net.JoinHostPort(w.host, strconv.Itoa(w.port))
	if err := libkite.Check(thread, "http", "server", "webhook", bindAddr); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "tls_cert", libkite.CanonicalizePath(w.tlsCert)); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "tls_key", libkite.CanonicalizePath(w.tlsKey)); err != nil {
		return nil, err
	}

	reloader, err := newTLSCertReloader(w.tlsCert, w.tlsKey)
	if err != nil {
		return nil, fmt.Errorf("k8s.webhook.%s: failed to load TLS cert: %w", caller, err)
	}

	tlsConfig := &tls.Config{
		GetCertificate: reloader.GetCertificate,
		MinVersion:     tls.VersionTLS12,
	}

	rawLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, fmt.Errorf("k8s.webhook.%s: listen on %s: %w", caller, bindAddr, err)
	}

	boundPort := w.port
	if tcpAddr, ok := rawLn.Addr().(*net.TCPAddr); ok {
		boundPort = tcpAddr.Port
	}
	ln := tls.NewListener(rawLn, tlsConfig)

	mux := w.buildMux(thread)
	baseCtx := libkite.ThreadContext(thread)
	server := &gohttp.Server{
		Handler:           mux,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	done := make(chan struct{})
	w.server = server
	w.done = done
	w.running = true
	w.boundPort = boundPort

	fmt.Fprintf(os.Stderr, "k8s.webhook: serving %d route(s) on %s (TLS)\n", len(w.routes), rawLn.Addr().String())

	go func() {
		defer close(done)
		if err := server.Serve(ln); err != nil && !errors.Is(err, gohttp.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "k8s.webhook: %v\n", err)
		}
		w.mu.Lock()
		w.running = false
		w.server = nil
		w.mu.Unlock()
	}()

	go func() {
		select {
		case <-baseCtx.Done():
			w.shutdownInternal(5 * time.Second)
		case <-done:
		}
	}()

	libkite.RegisterCleanup(thread, func() {
		w.shutdownInternal(5 * time.Second)
	})
	return done, nil
}

func (w *K8sWebhook) buildMux(thread *starlark.Thread) *gohttp.ServeMux {
	mux := gohttp.NewServeMux()
	mux.HandleFunc("/healthz", func(rw gohttp.ResponseWriter, r *gohttp.Request) {
		if r.Method != gohttp.MethodGet && r.Method != gohttp.MethodHead {
			gohttp.Error(rw, "method not allowed", gohttp.StatusMethodNotAllowed)
			return
		}
		rw.WriteHeader(gohttp.StatusOK)
		if r.Method == gohttp.MethodGet {
			_, _ = rw.Write([]byte("ok\n"))
		}
	})
	for path, rt := range w.routes {
		mux.Handle(path, &webhookHandler{
			validateFn: rt.validateFn,
			mutateFn:   rt.mutateFn,
			thread:     thread,
		})
	}
	return mux
}

func (w *K8sWebhook) shutdownInternal(timeout time.Duration) {
	w.mu.Lock()
	srv := w.server
	done := w.done
	w.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if done != nil {
		<-done
	}
}

type tlsCertReloader struct {
	certPath string
	keyPath  string

	mu      sync.RWMutex
	certPEM []byte
	keyPEM  []byte
	cert    *tls.Certificate
}

func newTLSCertReloader(certPath, keyPath string) (*tlsCertReloader, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &tlsCertReloader{
		certPath: certPath,
		keyPath:  keyPath,
		certPEM:  certPEM,
		keyPEM:   keyPEM,
		cert:     &cert,
	}, nil
}

func (r *tlsCertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	certPEM, certErr := os.ReadFile(r.certPath)
	keyPEM, keyErr := os.ReadFile(r.keyPath)
	if certErr == nil && keyErr == nil {
		r.mu.RLock()
		unchanged := bytes.Equal(certPEM, r.certPEM) && bytes.Equal(keyPEM, r.keyPEM)
		cached := r.cert
		r.mu.RUnlock()
		if unchanged {
			return cached, nil
		}
		newCert, parseErr := tls.X509KeyPair(certPEM, keyPEM)
		if parseErr == nil {
			r.mu.Lock()
			r.certPEM = certPEM
			r.keyPEM = keyPEM
			r.cert = &newCert
			r.mu.Unlock()
			return &newCert, nil
		}
		fmt.Fprintf(os.Stderr, "k8s.webhook: failed to reload TLS key pair (keeping previous cert): %v\n", parseErr)
	} else {
		readErr := certErr
		if readErr == nil {
			readErr = keyErr
		}
		fmt.Fprintf(os.Stderr, "k8s.webhook: failed to read TLS files (keeping previous cert): %v\n", readErr)
	}

	r.mu.RLock()
	cached := r.cert
	r.mu.RUnlock()
	return cached, nil
}

// webhookHandler handles AdmissionReview requests.
type webhookHandler struct {
	validateFn starlark.Callable
	mutateFn   starlark.Callable
	thread     *starlark.Thread
}

func (wh *webhookHandler) ServeHTTP(w gohttp.ResponseWriter, r *gohttp.Request) {
	if r.Method != "POST" {
		gohttp.Error(w, "method not allowed", gohttp.StatusMethodNotAllowed)
		return
	}

	r.Body = gohttp.MaxBytesReader(w, r.Body, 10<<20)
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		gohttp.Error(w, "failed to read body", gohttp.StatusBadRequest)
		return
	}

	var review map[string]any
	if err := json.Unmarshal(body, &review); err != nil {
		gohttp.Error(w, "invalid JSON", gohttp.StatusBadRequest)
		return
	}

	request, ok := review["request"].(map[string]any)
	if !ok {
		gohttp.Error(w, "missing request field", gohttp.StatusBadRequest)
		return
	}

	uid, ok := request["uid"].(string)
	if !ok || uid == "" {
		gohttp.Error(w, "missing or empty request.uid", gohttp.StatusBadRequest)
		return
	}

	object, ok := request["object"].(map[string]any)
	if !ok {
		gohttp.Error(w, "missing request.object", gohttp.StatusBadRequest)
		return
	}

	// Snapshot serialized original JSON once before handlers run so mutation diffs avoid a duplicate copy.
	var originalBytes []byte
	if wh.mutateFn != nil {
		originalBytes, err = json.Marshal(object)
		if err != nil {
			gohttp.Error(w, "failed to snapshot object", gohttp.StatusInternalServerError)
			return
		}
	}

	objectAttr := NewAttrDict(object)

	childThread, stopWatch := newChildThread(wh.thread, "webhook-handler", r.Context())
	defer stopWatch()

	// Dispatch to the appropriate handler.
	// If both validate and mutate are set, validate runs first — rejection skips mutation.
	var response map[string]any

	if wh.validateFn != nil {
		result, callErr := libkite.CallSafe(childThread, wh.validateFn, starlark.Tuple{objectAttr}, nil)
		response = buildValidationResponse(uid, result, callErr)
		if allowed, ok := response["allowed"].(bool); ok && !allowed {
			// Validation rejected — skip mutation, return immediately
			writeAdmissionResponse(w, response)
			return
		}
	}

	if wh.mutateFn != nil {
		result, callErr := libkite.CallSafe(childThread, wh.mutateFn, starlark.Tuple{objectAttr}, nil)
		response = buildMutationResponse(uid, originalBytes, result, callErr)
	}

	writeAdmissionResponse(w, response)
}

func writeAdmissionResponse(w gohttp.ResponseWriter, response map[string]any) {
	reviewResponse := map[string]any{
		"apiVersion": "admission.k8s.io/v1",
		"kind":       "AdmissionReview",
		"response":   response,
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(reviewResponse); err != nil {
		fmt.Fprintf(os.Stderr, "k8s.webhook: failed to write response: %v\n", err)
	}
}

// ============================================================================
// Response builders
// ============================================================================

func buildValidationResponse(uid string, result starlark.Value, err error) map[string]any {
	resp := map[string]any{"uid": uid}

	if err != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": err.Error()}
		return resp
	}

	if b, ok := result.(starlark.Bool); ok {
		resp["allowed"] = bool(b)
		return resp
	}

	dict, ok, err := libkite.ValueToDict(result)
	if err != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("validate handler return conversion error: %v", err)}
		return resp
	}
	if !ok {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("validate handler must return bool, dict, or struct, got %s", result.Type())}
		return resp
	}

	allowed, found, getErr := dict.Get(starlark.String("allowed"))
	if getErr != nil || !found {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": "validate handler must return dict with 'allowed' key"}
		return resp
	}

	allowedBool, ok := allowed.(starlark.Bool)
	if !ok {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("'allowed' must be bool, got %s", allowed.Type())}
		return resp
	}

	resp["allowed"] = bool(allowedBool)

	if msg, found, getErr := dict.Get(starlark.String("message")); getErr == nil && found {
		if s, ok := starlark.AsString(msg); ok && s != "" {
			resp["status"] = map[string]any{"message": s}
		}
	}

	return resp
}

func buildMutationResponse(uid string, originalBytes []byte, result starlark.Value, err error) map[string]any {
	resp := map[string]any{"uid": uid, "allowed": true}

	if err != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": err.Error()}
		return resp
	}

	if result == nil || result == starlark.None {
		return resp
	}

	modified, ok, convErr := libkite.ValueToMap(result)
	if convErr != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("mutate handler return conversion error: %v", convErr)}
		return resp
	}
	if !ok {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("mutate handler must return dict, AttrDict, or struct, got %s", result.Type())}
		return resp
	}

	if modified == nil {
		return resp
	}

	modifiedBytes, err := json.Marshal(modified)
	if err != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("failed to marshal modified: %v", err)}
		return resp
	}

	patches, err := jsonpatch.CreatePatch(originalBytes, modifiedBytes)
	if err != nil {
		resp["allowed"] = false
		resp["status"] = map[string]any{"message": fmt.Sprintf("failed to generate patch: %v", err)}
		return resp
	}

	if len(patches) > 0 {
		patchBytes, marshalErr := json.Marshal(patches)
		if marshalErr != nil {
			resp["allowed"] = false
			resp["status"] = map[string]any{"message": fmt.Sprintf("failed to marshal patches: %v", marshalErr)}
			return resp
		}
		resp["patchType"] = "JSONPatch"
		resp["patch"] = base64.StdEncoding.EncodeToString(patchBytes)
	}

	return resp
}
