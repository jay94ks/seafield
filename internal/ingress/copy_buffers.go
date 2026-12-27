// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"sync"
)

// A response body is copied through a 32 KiB buffer. A realtime connection (an
// event stream or an upgraded connection) holds its buffer for as long as it
// is open and mostly waits, so it copies through 4 KiB.
const (
	copyBufferBytes     = 32 << 10
	realtimeBufferBytes = 4 << 10
)

var realtimeBuffers = sync.Pool{New: func() any { return new([realtimeBufferBytes]byte) }}

// eventStream reports whether resp is a server-sent event stream.
func eventStream(resp *http.Response) bool {
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return err == nil && kind == "text/event-stream"
}

// responseBuffers is the buffer pool of one proxied request: large buffers
// until the response turns out to be realtime.
type responseBuffers struct {
	large    httputil.BufferPool
	realtime bool
}

func (p *responseBuffers) Get() []byte {
	if p.realtime {
		return realtimeBuffers.Get().(*[realtimeBufferBytes]byte)[:]
	}
	return p.large.Get()
}

func (p *responseBuffers) Put(b []byte) {
	if len(b) == realtimeBufferBytes {
		realtimeBuffers.Put((*[realtimeBufferBytes]byte)(b))
		return
	}
	p.large.Put(b)
}

// copyRealtime is io.Copy through a realtime buffer. It takes neither side's
// ReadFrom or WriteTo, which would bring their own larger buffers.
func copyRealtime(dst io.Writer, src io.Reader) (written int64, err error) {
	b := realtimeBuffers.Get().(*[realtimeBufferBytes]byte)
	defer realtimeBuffers.Put(b)
	for {
		n, readErr := src.Read(b[:])
		if n > 0 {
			m, writeErr := dst.Write(b[:n])
			written += int64(m)
			if writeErr != nil {
				return written, writeErr
			}
			if m != n {
				return written, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
}

// WriteTo and ReadFrom are what io.Copy uses for the two directions of an
// upgraded connection.
func (u *upgradedBody) WriteTo(w io.Writer) (int64, error)  { return copyRealtime(w, u) }
func (u *upgradedBody) ReadFrom(r io.Reader) (int64, error) { return copyRealtime(u, r) }
