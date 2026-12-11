package http

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sync"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	iomod "github.com/project-starkite/starkite/libkite/modules/io"
)

type responseBodyState struct {
	mu      sync.Mutex
	body    io.ReadCloser
	claimed bool
	closed  bool
}

func (s *responseBodyState) closeIfUnclaimed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.claimed && !s.closed && s.body != nil {
		s.closed = true
		_ = s.body.Close()
	}
}

// Response is a Starlark value representing an HTTP response.
type Response struct {
	statusCode int
	status     string
	headers    *starlark.Dict

	// Streaming support
	rawResp      *http.Response
	state        *responseBodyState
	mu           sync.Mutex
	bodyBytes    []byte
	bodyCached   bool
	readerOpened bool
}

var (
	_ starlark.Value    = (*Response)(nil)
	_ starlark.HasAttrs = (*Response)(nil)
)

func (r *Response) String() string        { return fmt.Sprintf("http.response(%d)", r.statusCode) }
func (r *Response) Type() string          { return "http.response" }
func (r *Response) Truth() starlark.Bool  { return starlark.True }
func (r *Response) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: http.response") }
func (r *Response) Freeze() {
	if r.headers != nil {
		r.headers.Freeze()
	}
}

func (r *Response) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("http.response", name, r.methodBuiltin); handled {
		return v, err
	}

	// Properties
	switch name {
	case "status_code":
		return starlark.MakeInt(r.statusCode), nil
	case "status":
		return starlark.String(r.status), nil
	case "body":
		val, err := r.getBodyBytes()
		if err != nil {
			return nil, err
		}
		return starlark.Bytes(val), nil
	case "headers":
		if r.headers == nil {
			return starlark.NewDict(0), nil
		}
		return r.headers, nil
	}

	// Methods
	if method := r.methodBuiltin(name); method != nil {
		return method, nil
	}
	return nil, nil
}

func (r *Response) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "get_text":
		return starlark.NewBuiltin("http.response.get_text", r.getTextMethod)
	case "get_bytes":
		return starlark.NewBuiltin("http.response.get_bytes", r.getBytesMethod)
	case "get_reader":
		return starlark.NewBuiltin("http.response.get_reader", r.getReaderMethod)
	}
	return nil
}

func (r *Response) AttrNames() []string {
	return []string{
		"body", "get_bytes", "get_reader", "get_text", "headers", "status", "status_code",
		"try_get_bytes", "try_get_reader", "try_get_text",
	}
}

func (r *Response) getBodyBytes() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.bodyCached {
		return r.bodyBytes, nil
	}
	if r.readerOpened {
		return nil, fmt.Errorf("http.response: stream reader was already opened")
	}
	if r.rawResp == nil || r.rawResp.Body == nil {
		return nil, fmt.Errorf("http.response: response body is not available")
	}
	if r.state != nil {
		r.state.mu.Lock()
		r.state.claimed = true
		r.state.mu.Unlock()
	}

	const maxHTTPResponseBodyBytes int64 = 256 << 20

	defer r.rawResp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.rawResp.Body, maxHTTPResponseBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("http.response: failed to read body: %w", err)
	}
	if int64(len(data)) > maxHTTPResponseBodyBytes {
		return nil, fmt.Errorf("http.response: response body exceeds maximum size (%d bytes)", maxHTTPResponseBodyBytes)
	}
	r.bodyBytes = data
	r.bodyCached = true
	return r.bodyBytes, nil
}

func (r *Response) getTextMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("http.response.get_text: takes no arguments")
	}
	data, err := r.getBodyBytes()
	if err != nil {
		return nil, err
	}
	return starlark.String(string(data)), nil
}

func (r *Response) getBytesMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("http.response.get_bytes: takes no arguments")
	}
	data, err := r.getBodyBytes()
	if err != nil {
		return nil, err
	}
	return starlark.Bytes(data), nil
}

func (r *Response) getReaderMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("http.response.get_reader: takes no arguments")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.bodyCached {
		return iomod.NewReader(bytes.NewReader(r.bodyBytes), "http-response-cached"), nil
	}
	if r.readerOpened {
		return nil, fmt.Errorf("http.response.get_reader: stream reader was already opened")
	}
	if r.rawResp == nil || r.rawResp.Body == nil {
		return nil, fmt.Errorf("http.response.get_reader: response body is not available")
	}

	r.readerOpened = true
	if r.state != nil {
		r.state.mu.Lock()
		r.state.claimed = true
		r.state.mu.Unlock()
	}
	body := r.rawResp.Body
	libkite.RegisterCleanup(thread, func() {
		_ = body.Close()
	})
	return iomod.NewReader(body, "http-response"), nil
}

func (r *Response) closeBody() {
	r.mu.Lock()
	claimed := r.bodyCached || r.readerOpened
	r.mu.Unlock()
	if claimed || r.state == nil {
		return
	}
	r.state.closeIfUnclaimed()
}

func newResponse(resp *http.Response) *Response {
	headersDict := starlark.NewDict(len(resp.Header))
	for k, v := range resp.Header {
		if len(v) == 1 {
			headersDict.SetKey(starlark.String(k), starlark.String(v[0]))
		} else {
			elems := make([]starlark.Value, len(v))
			for i, hv := range v {
				elems[i] = starlark.String(hv)
			}
			headersDict.SetKey(starlark.String(k), starlark.NewList(elems))
		}
	}
	state := &responseBodyState{body: resp.Body}
	r := &Response{
		statusCode: resp.StatusCode,
		status:     resp.Status,
		headers:    headersDict,
		rawResp:    resp,
		state:      state,
	}
	if resp.Body != nil {
		runtime.AddCleanup(r, func(s *responseBodyState) {
			s.closeIfUnclaimed()
		}, state)
	}
	return r
}

func newDryRunResponse(method, url string) *Response {
	body := fmt.Sprintf("[DRY RUN] Would %s %s", method, url)
	return &Response{
		statusCode: 200,
		status:     "200 OK",
		bodyBytes:  []byte(body),
		bodyCached: true,
		headers:    starlark.NewDict(0),
	}
}
