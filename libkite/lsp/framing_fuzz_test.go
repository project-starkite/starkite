package lsp

import (
	"bytes"
	"io"
	"testing"
)

// FuzzBoundedReader verifies that LSP Content-Length frame parsing enforces bounds
// across arbitrary byte streams and varying read buffer sizes without panics or leaks.
func FuzzBoundedReader(f *testing.F) {
	f.Add([]byte("Content-Length: 10\r\n\r\n{\"id\":1}\r\n"), uint8(1))
	f.Add([]byte("Content-Length: 99999999\r\n\r\n{}"), uint8(4))
	f.Add([]byte("X-Header: a\r\nContent-Length: 2\r\nContent-Length: 3\r\n\r\nhi"), uint8(16))
	f.Add([]byte("\r\n\r\n"), uint8(8))
	f.Add([]byte("MalformedHeaderWithoutColon\r\n\r\n"), uint8(2))
	f.Add([]byte("Content-Length: -1\r\n\r\n"), uint8(3))

	f.Fuzz(func(t *testing.T, data []byte, step uint8) {
		if len(data) > 16<<10 {
			return
		}
		bufSize := int(step%64) + 1
		r := NewBoundedReader(bytes.NewReader(data), FramingLimits{
			MaxHeaderLineBytes: 256,
			MaxHeaders:         8,
			MaxContentLength:   1024,
		})

		buf := make([]byte, bufSize)
		total := 0
		for range 10000 {
			n, err := r.Read(buf)
			if n < 0 || n > bufSize {
				t.Fatalf("Read returned out-of-range byte count %d (bufSize=%d)", n, bufSize)
			}
			total += n
			if total > len(data) {
				t.Fatalf("boundedReader emitted more bytes (%d) than input (%d)", total, len(data))
			}
			if err != nil {
				break
			}
		}
		// Drain with io.Discard only via tiny final read when EOF isn't reached; no hang.
		if total > 0 && bufSize == 0 {
			_, _ = io.Copy(io.Discard, r)
		}
	})
}
