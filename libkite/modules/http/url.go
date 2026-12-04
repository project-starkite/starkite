package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

// URL is a Starlark value representing an HTTP URL with method calls.
type URL struct {
	rawURL string
	module *Module
}

var (
	_ starlark.Value    = (*URL)(nil)
	_ starlark.HasAttrs = (*URL)(nil)
)

func (u *URL) String() string        { return fmt.Sprintf("http.url(%q)", u.rawURL) }
func (u *URL) Type() string          { return "http.url" }
func (u *URL) Freeze()               {} // immutable
func (u *URL) Truth() starlark.Bool  { return starlark.Bool(u.rawURL != "") }
func (u *URL) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: http.url") }

func (u *URL) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("http.url", name, u.methodBuiltin); handled {
		return v, err
	}

	if method := u.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (u *URL) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "get":
		return starlark.NewBuiltin("http.url.get", u.getMethod)
	case "post":
		return starlark.NewBuiltin("http.url.post", u.postMethod)
	case "put":
		return starlark.NewBuiltin("http.url.put", u.putMethod)
	case "patch":
		return starlark.NewBuiltin("http.url.patch", u.patchMethod)
	case "delete":
		return starlark.NewBuiltin("http.url.delete", u.deleteMethod)
	}
	return nil
}

func (u *URL) AttrNames() []string {
	return []string{
		"delete", "get", "patch", "post", "put",
		"try_delete", "try_get", "try_patch", "try_post", "try_put",
	}
}

func (u *URL) getMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return u.doRequest(thread, "GET", false, args, kwargs)
}

func (u *URL) postMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return u.doRequest(thread, "POST", true, args, kwargs)
}

func (u *URL) putMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return u.doRequest(thread, "PUT", true, args, kwargs)
}

func (u *URL) patchMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return u.doRequest(thread, "PATCH", true, args, kwargs)
}

func (u *URL) deleteMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return u.doRequest(thread, "DELETE", false, args, kwargs)
}

func (u *URL) doRequest(thread *starlark.Thread, method string, hasBody bool, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var body starlark.Value = starlark.None
	var headers *starlark.Dict
	var timeoutStr string

	// Parse positional body arg for POST/PUT/PATCH
	if hasBody && len(args) > 0 {
		body = args[0]
		args = args[1:]
	}

	if len(args) > 0 {
		return nil, fmt.Errorf("http.url.%s: unexpected positional arguments", strings.ToLower(method))
	}

	// Parse kwargs
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "body":
			body = kv[1]
		case "headers":
			if kv[1] != nil && kv[1] != starlark.None {
				d, ok, err := libkite.ValueToDict(kv[1])
				if err != nil {
					return nil, fmt.Errorf("http.url.%s: headers: %w", strings.ToLower(method), err)
				}
				if !ok {
					return nil, fmt.Errorf("http.url.%s: headers must be a dict or struct, got %s", strings.ToLower(method), kv[1].Type())
				}
				headers = d
			}
		case "timeout":
			if s, ok := starlark.AsString(kv[1]); ok {
				timeoutStr = s
			} else {
				return nil, fmt.Errorf("http.url.%s: timeout must be a string (e.g. \"5s\"), got %s", strings.ToLower(method), kv[1].Type())
			}
		default:
			return nil, fmt.Errorf("http.url.%s: unexpected keyword argument %q", strings.ToLower(method), key)
		}
	}

	// Permission check
	if err := libkite.Check(thread, "http", "client", method, u.rawURL); err != nil {
		return nil, err
	}

	// Dry run check
	if u.module.config != nil && u.module.config.DryRun {
		return newDryRunResponse(method, u.rawURL), nil
	}

	// Build request body
	var reqBody io.Reader
	var isDict bool
	if body != starlark.None {
		switch v := body.(type) {
		case starlark.String:
			reqBody = bytes.NewBufferString(string(v))
		case starlark.Bytes:
			reqBody = bytes.NewReader([]byte(v))
		case *starlark.Dict, *starlarkstruct.Struct, *libkite.AttrDict:
			isDict = true
			goVal, _, err := libkite.ValueToMap(v)
			if err != nil {
				return nil, err
			}
			jsonData, err := json.Marshal(goVal)
			if err != nil {
				return nil, err
			}
			reqBody = bytes.NewBuffer(jsonData)
		default:
			reqBody = bytes.NewBufferString(body.String())
		}
	}

	// Create request bound to the thread's execution context
	req, err := http.NewRequestWithContext(libkite.ThreadContext(thread), method, u.rawURL, reqBody)
	if err != nil {
		return nil, err
	}

	// Add global headers
	u.module.mu.RLock()
	for k, v := range u.module.headers {
		req.Header.Set(k, v)
	}
	u.module.mu.RUnlock()

	// Add request-specific headers
	if headers != nil {
		for _, item := range headers.Items() {
			k, kOk := starlark.AsString(item[0])
			v, vOk := starlark.AsString(item[1])
			if !kOk || !vOk {
				return nil, fmt.Errorf("http.url.%s: headers keys and values must be strings", strings.ToLower(method))
			}
			req.Header.Set(k, v)
		}
	}

	// Set default Content-Type for JSON dict bodies without clobbering caller headers.
	if isDict && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	// Create client with shared transport, redirect permission checks, and timeout override
	u.module.mu.RLock()
	baseTimeout := u.module.timeout
	transport := u.module.transport
	u.module.mu.RUnlock()
	if timeoutStr != "" {
		d, err := libkite.ParseDuration(timeoutStr, "http.url."+strings.ToLower(method), "timeout")
		if err != nil {
			return nil, err
		}
		baseTimeout = d
	}
	client := &http.Client{
		Timeout:   baseTimeout,
		Transport: transport,
		CheckRedirect: func(redirectReq *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return libkite.Check(thread, "http", "client", redirectReq.Method, redirectReq.URL.String())
		},
	}

	// Execute request
	resp, err := client.Do(req)
	if err != nil {
		return nil, libkite.WrapOSPermissionError("http", "client", u.rawURL, err)
	}

	respObj := newResponse(resp)
	libkite.RegisterCleanup(thread, respObj.closeBody)
	return respObj, nil
}
