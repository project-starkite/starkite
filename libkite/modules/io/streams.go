package iomod

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

type streamCloseState struct {
	mu      sync.Mutex
	closed  bool
	flusher interface{ Flush() error }
	closer  io.Closer
}

func (s *streamCloseState) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true

	var errs []error
	if s.flusher != nil {
		if err := s.flusher.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.closer != nil {
		if err := s.closer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// starlarkReader wraps a Go io.Reader as a Starlark value.
type starlarkReader struct {
	reader    io.Reader
	state     *streamCloseState
	closed    bool
	streaming bool
	mu        sync.Mutex
	name      string
}

var (
	_ starlark.Value         = (*starlarkReader)(nil)
	_ starlark.HasAttrs      = (*starlarkReader)(nil)
	_ libkite.StarlarkReader = (*starlarkReader)(nil)
	_ io.Closer              = (*starlarkReader)(nil)
)

// NewReader wraps r as an io.reader Starlark value.
func NewReader(r io.Reader, name string) starlark.Value {
	var closer io.Closer
	if c, ok := r.(io.Closer); ok {
		closer = c
	}
	return NewReaderWithCloser(r, closer, name)
}

// NewReaderWithCloser wraps r as an io.reader Starlark value with an explicit closer.
func NewReaderWithCloser(r io.Reader, closer io.Closer, name string) starlark.Value {
	state := &streamCloseState{closer: closer}
	sr := &starlarkReader{
		reader: r,
		state:  state,
		name:   name,
	}
	if closer != nil {
		runtime.AddCleanup(sr, func(s *streamCloseState) {
			_ = s.close()
		}, state)
	}
	return sr
}

func (r *starlarkReader) String() string        { return fmt.Sprintf("<io.reader name=%q>", r.name) }
func (r *starlarkReader) Type() string          { return "io.reader" }
func (r *starlarkReader) Freeze()               {}
func (r *starlarkReader) Truth() starlark.Bool  { return starlark.True }
func (r *starlarkReader) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: io.reader") }

func (r *starlarkReader) Reader() io.Reader { return r.reader }

func (r *starlarkReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	state := r.state
	r.mu.Unlock()
	if state != nil {
		return state.close()
	}
	return nil
}

func (r *starlarkReader) Attr(name string) (starlark.Value, error) {
	switch name {
	case "read":
		return starlark.NewBuiltin("io.reader.read", r.readCmd), nil
	case "bytes":
		return starlark.NewBuiltin("io.reader.bytes", r.bytesCmd), nil
	case "text", "get_text":
		return starlark.NewBuiltin("io.reader.text", r.textCmd), nil
	case "lines":
		return starlark.NewBuiltin("io.reader.lines", r.linesCmd), nil
	case "close":
		return starlark.NewBuiltin("io.reader.close", r.closeCmd), nil
	}
	return nil, nil
}

func (r *starlarkReader) AttrNames() []string {
	return []string{"bytes", "close", "get_text", "lines", "read", "text"}
}

func (r *starlarkReader) readCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var count int
	if err := starlark.UnpackArgs("read", args, kwargs, "count", &count); err != nil {
		return nil, err
	}
	if count < 0 {
		return nil, fmt.Errorf("io.reader.read: count cannot be negative")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("io.reader.read: reader is closed")
	}

	buf := make([]byte, count)
	n, err := r.reader.Read(buf)
	if n > 0 {
		return starlark.Bytes(buf[:n]), nil
	}
	if err != nil {
		if err == io.EOF {
			return starlark.Bytes(""), nil
		}
		return nil, fmt.Errorf("io.reader.read: %w", err)
	}

	return starlark.Bytes(""), nil
}

const maxStreamReadBytes int64 = 256 << 20

func readStreamBounded(r io.Reader, limit int64, label string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: stream exceeds maximum read size (%d bytes)", label, limit)
	}
	return data, nil
}

func (r *starlarkReader) bytesCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("bytes", args, kwargs); err != nil {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("io.reader.bytes: reader is closed")
	}

	data, err := readStreamBounded(r.reader, maxStreamReadBytes, "io.reader.bytes")
	if r.state != nil {
		_ = r.state.close()
	}
	r.closed = true

	if err != nil {
		return nil, err
	}

	return starlark.Bytes(data), nil
}

func (r *starlarkReader) textCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs); err != nil {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("io.reader.text: reader is closed")
	}

	data, err := readStreamBounded(r.reader, maxStreamReadBytes, "io.reader.text")
	if r.state != nil {
		_ = r.state.close()
	}
	r.closed = true

	if err != nil {
		return nil, err
	}

	return starlark.String(string(data)), nil
}

func (r *starlarkReader) linesCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("lines", args, kwargs); err != nil {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("io.reader.lines: reader is closed")
	}
	if r.streaming {
		return nil, fmt.Errorf("io.reader.lines: line iterator already started")
	}
	r.streaming = true

	bufReader := bufio.NewReader(r.reader)
	it := &starlarkLineIterator{
		reader:  bufReader,
		closeFn: r.Close,
	}

	return it, nil
}

// starlarkLineIterator implements starlark.Iterator for streaming lines.
type starlarkLineIterator struct {
	reader  *bufio.Reader
	closeFn func() error
	mu      sync.Mutex
	done    bool
	err     error
}

// Err returns the non-EOF read error encountered during iteration, if any.
func (it *starlarkLineIterator) Err() error {
	it.mu.Lock()
	defer it.mu.Unlock()
	return it.err
}

var (
	_ starlark.Value    = (*starlarkLineIterator)(nil)
	_ starlark.Iterable = (*starlarkLineIterator)(nil)
	_ starlark.Iterator = (*starlarkLineIterator)(nil)
)

func (it *starlarkLineIterator) String() string       { return "<io.line_iterator>" }
func (it *starlarkLineIterator) Type() string         { return "io.line_iterator" }
func (it *starlarkLineIterator) Freeze()              {}
func (it *starlarkLineIterator) Truth() starlark.Bool { return starlark.True }
func (it *starlarkLineIterator) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: io.line_iterator")
}

func (it *starlarkLineIterator) Iterate() starlark.Iterator { return it }

func (it *starlarkLineIterator) Next(p *starlark.Value) bool {
	it.mu.Lock()
	defer it.mu.Unlock()

	if it.done {
		return false
	}

	line, err := it.reader.ReadString('\n')
	if err != nil {
		it.done = true
		if err == io.EOF {
			if line != "" {
				*p = starlark.String(line)
				return true
			}
			if it.closeFn != nil {
				_ = it.closeFn()
			}
			return false
		}
		it.err = err
		fmt.Fprintf(os.Stderr, "io.reader.lines: read error: %v\n", err)
		if it.closeFn != nil {
			_ = it.closeFn()
		}
		return false
	}
	*p = starlark.String(line)
	return true
}

func (it *starlarkLineIterator) Done() {
	it.mu.Lock()
	defer it.mu.Unlock()
	it.done = true
	if it.closeFn != nil {
		_ = it.closeFn()
	}
}

func (r *starlarkReader) closeCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("close", args, kwargs); err != nil {
		return nil, err
	}

	if err := r.Close(); err != nil {
		return nil, fmt.Errorf("io.reader.close: %w", err)
	}
	return starlark.None, nil
}

// starlarkWriter wraps a Go io.Writer as a Starlark value.
type starlarkWriter struct {
	writer io.Writer
	state  *streamCloseState
	closed bool
	mu     sync.Mutex
	name   string
}

var (
	_ starlark.Value         = (*starlarkWriter)(nil)
	_ starlark.HasAttrs      = (*starlarkWriter)(nil)
	_ libkite.StarlarkWriter = (*starlarkWriter)(nil)
	_ io.Closer              = (*starlarkWriter)(nil)
)

// NewWriter wraps w as an io.writer Starlark value.
func NewWriter(w io.Writer, name string) starlark.Value {
	var closer io.Closer
	if c, ok := w.(io.Closer); ok {
		closer = c
	}
	return NewWriterWithCloser(w, closer, name)
}

// NewWriterWithCloser wraps w as an io.writer Starlark value with an explicit closer.
func NewWriterWithCloser(w io.Writer, closer io.Closer, name string) starlark.Value {
	var flusher interface{ Flush() error }
	if f, ok := w.(interface{ Flush() error }); ok {
		flusher = f
	}
	state := &streamCloseState{
		flusher: flusher,
		closer:  closer,
	}
	sw := &starlarkWriter{
		writer: w,
		state:  state,
		name:   name,
	}
	if flusher != nil || closer != nil {
		runtime.AddCleanup(sw, func(s *streamCloseState) {
			_ = s.close()
		}, state)
	}
	return sw
}

func (w *starlarkWriter) String() string        { return fmt.Sprintf("<io.writer name=%q>", w.name) }
func (w *starlarkWriter) Type() string          { return "io.writer" }
func (w *starlarkWriter) Freeze()               {}
func (w *starlarkWriter) Truth() starlark.Bool  { return starlark.True }
func (w *starlarkWriter) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: io.writer") }

func (w *starlarkWriter) Writer() io.Writer { return w.writer }

func (w *starlarkWriter) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	state := w.state
	w.mu.Unlock()
	if state != nil {
		return state.close()
	}
	return nil
}

func (w *starlarkWriter) Attr(name string) (starlark.Value, error) {
	switch name {
	case "write":
		return starlark.NewBuiltin("io.writer.write", w.writeCmd), nil
	case "close":
		return starlark.NewBuiltin("io.writer.close", w.closeCmd), nil
	}
	return nil, nil
}

func (w *starlarkWriter) AttrNames() []string {
	return []string{"write", "close"}
}

func (w *starlarkWriter) writeCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var data starlark.Value
	if err := starlark.UnpackArgs("write", args, kwargs, "data", &data); err != nil {
		return nil, err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, fmt.Errorf("io.writer.write: writer is closed")
	}

	switch v := data.(type) {
	case starlark.String:
		n, err := w.writer.Write([]byte(v))
		if err != nil {
			return nil, fmt.Errorf("io.writer.write: %w", err)
		}
		return starlark.MakeInt(n), nil
	case starlark.Bytes:
		n, err := w.writer.Write([]byte(v))
		if err != nil {
			return nil, fmt.Errorf("io.writer.write: %w", err)
		}
		return starlark.MakeInt(n), nil
	default:
		if sr, ok := v.(libkite.StarlarkReader); ok {
			src := sr.Reader()
			n, err := io.Copy(w.writer, src)

			// Automatically close the reader on completion
			if rc, ok := src.(io.Closer); ok {
				rc.Close()
			} else if closer, ok := sr.(io.Closer); ok {
				closer.Close()
			}

			if err != nil {
				return nil, fmt.Errorf("io.writer.write: pipe failed: %w", err)
			}
			return starlark.MakeInt64(n), nil
		}
		return nil, fmt.Errorf("io.writer.write: unsupported type %s (must be string, bytes, or io.reader)", data.Type())
	}
}

func (w *starlarkWriter) closeCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("close", args, kwargs); err != nil {
		return nil, err
	}

	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("io.writer.close: %w", err)
	}
	return starlark.None, nil
}
