// Package http provides HTTP client and server functionality for starkite.
// This is a stateful module that self-configures.
package http

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

const ModuleName libkite.ModuleName = "http"

// Module implements HTTP client functionality.
type Module struct {
	once   sync.Once
	module starlark.Value
	config *libkite.ModuleConfig

	// HTTP configuration
	timeout   time.Duration
	headers   map[string]string
	transport *http.Transport
	mu        sync.RWMutex
}

func New() *Module {
	return &Module{
		timeout: 30 * time.Second,
		headers: make(map[string]string),
	}
}

func (m *Module) Name() libkite.ModuleName { return ModuleName }

func (m *Module) Description() string {
	return "http provides HTTP client and server: get, post, put, patch, delete, url, config, server, serve"
}

func (m *Module) Load(config *libkite.ModuleConfig) (starlark.StringDict, error) {
	m.once.Do(func() {
		m.config = config
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			m.transport = base.Clone()
		} else {
			m.transport = &http.Transport{}
		}
		m.module = libkite.NewTryModule(string(ModuleName), starlark.StringDict{
			// Client convenience shortcuts
			"get":    starlark.NewBuiltin("http.get", m.getFn),
			"post":   starlark.NewBuiltin("http.post", m.postFn),
			"put":    starlark.NewBuiltin("http.put", m.putFn),
			"patch":  starlark.NewBuiltin("http.patch", m.patchFn),
			"delete": starlark.NewBuiltin("http.delete", m.deleteFn),

			// Client core
			"url":    starlark.NewBuiltin("http.url", m.urlFactory),
			"config": starlark.NewBuiltin("http.config", m.configFn),

			// Server
			"server": starlark.NewBuiltin("http.server", m.serverConstructor),
			"serve":  starlark.NewBuiltin("http.serve", m.serveFn),
		})
	})
	return starlark.StringDict{string(ModuleName): m.module}, nil
}

func (m *Module) Aliases() starlark.StringDict { return nil }
func (m *Module) FactoryMethod() string        { return "server" }

// Close closes idle connections held by the module's shared transport.
func (m *Module) Close() error {
	if m.transport != nil {
		m.transport.CloseIdleConnections()
	}
	return nil
}

// urlFactory creates a URL object: http.url("https://example.com")
func (m *Module) urlFactory(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("http.url: expected 1 argument (url), got %d", len(args))
	}
	url, ok := starlark.AsString(args[0])
	if !ok {
		return nil, fmt.Errorf("http.url: url must be a string, got %s", args[0].Type())
	}
	return &URL{rawURL: url, module: m}, nil
}

// configFn configures the HTTP client.
// Usage: http.config(timeout="30s", headers={"Authorization": "Bearer token"})
func (m *Module) configFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	headers, filteredKwargs, err := filterDictKwarg(kwargs, "headers", "http.config")
	if err != nil {
		return nil, err
	}

	var timeoutStr string
	for _, kv := range filteredKwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "timeout":
			s, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("http.config: timeout must be a string (e.g. \"30s\"), got %s", kv[1].Type())
			}
			timeoutStr = s
		default:
			return nil, fmt.Errorf("http.config: unexpected keyword argument %q", key)
		}
	}

	if err := libkite.Check(thread, "http", "client", "config", ""); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if timeoutStr != "" {
		d, err := libkite.ParseDuration(timeoutStr, "http.config", "timeout")
		if err != nil {
			return nil, err
		}
		m.timeout = d
	}

	if headers != nil {
		for _, item := range headers.Items() {
			k, kOk := starlark.AsString(item[0])
			v, vOk := starlark.AsString(item[1])
			if !kOk || !vOk {
				return nil, fmt.Errorf("http.config: headers keys and values must be strings")
			}
			m.headers[k] = v
		}
	}

	return starlark.None, nil
}

// serverConstructor creates a new Server: http.server(port=8080, read_timeout="30s", ...).
func (m *Module) serverConstructor(thread *starlark.Thread, fn *starlark.Builtin,
	args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {

	rt := libkite.GetRuntime(thread)
	srv := newServer(rt, m.config)

	// Parse optional kwargs — all config consolidated on constructor
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "port":
			p, err := starlark.AsInt32(kv[1])
			if err != nil {
				return nil, fmt.Errorf("http.server: port must be an int, got %s", kv[1].Type())
			}
			srv.port = int(p)
		case "host":
			h, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("http.server: host must be a string, got %s", kv[1].Type())
			}
			srv.host = h
		case "tls_cert":
			c, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("http.server: tls_cert must be a string, got %s", kv[1].Type())
			}
			srv.tlsCert = c
		case "tls_key":
			k, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("http.server: tls_key must be a string, got %s", kv[1].Type())
			}
			srv.tlsKey = k
		case "read_timeout", "write_timeout", "idle_timeout", "shutdown_timeout":
			s, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("http.server: %s must be a string (e.g. \"30s\"), got %s", key, kv[1].Type())
			}
			d, err := libkite.ParseDuration(s, "http.server", key)
			if err != nil {
				return nil, err
			}
			switch key {
			case "read_timeout":
				srv.readTimeout = d
			case "write_timeout":
				srv.writeTimeout = d
			case "idle_timeout":
				srv.idleTimeout = d
			case "shutdown_timeout":
				srv.shutdownTimeout = d
			}
		case "max_header_bytes":
			v, err := starlark.AsInt32(kv[1])
			if err != nil || v < 0 {
				return nil, fmt.Errorf("http.server: max_header_bytes must be a non-negative int, got %s", kv[1].Type())
			}
			srv.maxHeaderBytes = int(v)
		case "max_body_bytes":
			iv, ok := kv[1].(starlark.Int)
			if !ok {
				return nil, fmt.Errorf("http.server: max_body_bytes must be an int, got %s", kv[1].Type())
			}
			v, ok := iv.Int64()
			if !ok || v < 0 {
				return nil, fmt.Errorf("http.server: max_body_bytes must be a non-negative int64")
			}
			srv.maxBodyBytes = v
		default:
			return nil, fmt.Errorf("http.server: unexpected keyword argument %q", key)
		}
	}

	if (srv.tlsCert != "") != (srv.tlsKey != "") {
		return nil, fmt.Errorf("http.server: both tls_cert and tls_key must be provided when configuring TLS")
	}

	addr := net.JoinHostPort(srv.host, strconv.Itoa(srv.port))
	if err := libkite.Check(thread, "http", "server", "server", addr); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("http.server: runtime not available")
	}

	return srv, nil
}

// serveFn is a one-liner shortcut: http.serve(handler_or_routes, port=8080, ...).
// First arg is a callable (single handler) or a dict (pattern→handler mapping).
// Remaining kwargs are server config. Creates a server, registers handlers, and blocks.
func (m *Module) serveFn(thread *starlark.Thread, fn *starlark.Builtin,
	args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {

	if len(args) != 1 {
		return nil, fmt.Errorf("http.serve: expected 1 argument (handler or routes dict), got %d", len(args))
	}
	handler := args[0]

	// Create server via serverConstructor with kwargs
	srvVal, err := m.serverConstructor(thread, fn, nil, kwargs)
	if err != nil {
		return nil, err
	}
	srv := srvVal.(*Server)

	// Register handler(s)
	if h, ok := handler.(starlark.Callable); ok {
		// Single callable → handle all paths
		srv.handlers = append(srv.handlers, registeredHandler{pattern: "/", handler: h})
	} else if d, ok, err := libkite.ValueToDict(handler); err != nil {
		return nil, fmt.Errorf("http.serve: routes: %w", err)
	} else if ok {
		for _, item := range d.Items() {
			pattern, ok := starlark.AsString(item[0])
			if !ok {
				return nil, fmt.Errorf("http.serve: route pattern must be a string, got %s", item[0].Type())
			}
			callable, ok := item[1].(starlark.Callable)
			if !ok {
				return nil, fmt.Errorf("http.serve: route handler must be callable, got %s", item[1].Type())
			}
			srv.handlers = append(srv.handlers, registeredHandler{pattern: pattern, handler: callable})
		}
	} else {
		return nil, fmt.Errorf("http.serve: first argument must be callable, dict, or struct, got %s", handler.Type())
	}

	// Block via serveMethod
	return srv.serveMethod(thread, fn, nil, nil)
}

func filterDictKwarg(kwargs []starlark.Tuple, name, caller string) (*starlark.Dict, []starlark.Tuple, error) {
	var dest *starlark.Dict
	filtered := make([]starlark.Tuple, 0, len(kwargs))
	for _, kv := range kwargs {
		if string(kv[0].(starlark.String)) == name {
			if kv[1] != nil && kv[1] != starlark.None {
				d, ok, err := libkite.ValueToDict(kv[1])
				if err != nil {
					return nil, nil, fmt.Errorf("%s: %s: %w", caller, name, err)
				}
				if !ok {
					return nil, nil, fmt.Errorf("%s: '%s' must be a dict or struct, got %s", caller, name, kv[1].Type())
				}
				dest = d
			}
		} else {
			filtered = append(filtered, kv)
		}
	}
	return dest, filtered, nil
}

// requestHelper executes an HTTP request given a method and arguments.
func (m *Module) requestHelper(method string, hasBody bool, thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 0 {
		var urlVal starlark.Value
		var filteredKwargs []starlark.Tuple
		for _, kv := range kwargs {
			if string(kv[0].(starlark.String)) == "url" {
				urlVal = kv[1]
			} else {
				filteredKwargs = append(filteredKwargs, kv)
			}
		}
		if urlVal == nil {
			return nil, fmt.Errorf("http.%s: expected at least 1 argument (url), got 0", strings.ToLower(method))
		}
		kwargs = filteredKwargs
		args = starlark.Tuple{urlVal}
	}

	urlStr, ok := starlark.AsString(args[0])
	if !ok {
		if uVal, ok := args[0].(*URL); ok {
			urlStr = uVal.rawURL
		} else {
			return nil, fmt.Errorf("http.%s: url must be a string, got %s", strings.ToLower(method), args[0].Type())
		}
	}

	u := &URL{rawURL: urlStr, module: m}
	return u.doRequest(thread, method, hasBody, args[1:], kwargs)
}

// getFn implements http.get(url, headers=None, timeout=None).
func (m *Module) getFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return m.requestHelper("GET", false, thread, fn, args, kwargs)
}

// postFn implements http.post(url, body=None, headers=None, timeout=None).
func (m *Module) postFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return m.requestHelper("POST", true, thread, fn, args, kwargs)
}

// putFn implements http.put(url, body=None, headers=None, timeout=None).
func (m *Module) putFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return m.requestHelper("PUT", true, thread, fn, args, kwargs)
}

// patchFn implements http.patch(url, body=None, headers=None, timeout=None).
func (m *Module) patchFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return m.requestHelper("PATCH", true, thread, fn, args, kwargs)
}

// deleteFn implements http.delete(url, headers=None, timeout=None).
func (m *Module) deleteFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return m.requestHelper("DELETE", false, thread, fn, args, kwargs)
}

// ExportedTypes implements libkite.TypedModule.
func (m *Module) ExportedTypes() []libkite.TypeDescriptor {
	return []libkite.TypeDescriptor{
		{
			Name:  "http.url",
			Doc:   "HTTP request builder URL object.",
			Value: &URL{},
			Returns: map[string]string{
				"get":        "http.response",
				"post":       "http.response",
				"put":        "http.response",
				"patch":      "http.response",
				"delete":     "http.response",
				"try_get":    "http.response",
				"try_post":   "http.response",
				"try_put":    "http.response",
				"try_patch":  "http.response",
				"try_delete": "http.response",
			},
		},
		{
			Name:  "http.response",
			Doc:   "HTTP response object containing status code, headers, and body accessors.",
			Value: &Response{},
			Returns: map[string]string{
				"get_reader": "io.reader",
			},
		},
		{
			Name:  "http.server",
			Doc:   "HTTP server instance for handling incoming requests.",
			Value: &Server{},
		},
		{
			Name:  "http.request",
			Doc:   "Incoming HTTP request passed to server route and middleware handlers.",
			Value: &Request{},
		},
	}
}
