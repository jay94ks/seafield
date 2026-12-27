// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"testing"
)

type sizes struct {
	io.Writer
	largest int
}

func (s *sizes) Write(p []byte) (int, error) {
	s.largest = max(s.largest, len(p))
	return s.Writer.Write(p)
}

type pipeEnd struct {
	net.Conn
	in  *bytes.Reader
	out *sizes
}

func (p pipeEnd) Read(b []byte) (int, error)  { return p.in.Read(b) }
func (p pipeEnd) Write(b []byte) (int, error) { return p.out.Write(b) }

// Event streams and both directions of an upgraded connection copy through
// the small buffer; every byte still arrives and is counted.
func TestRealtimeCopiesUseTheSmallBuffer(t *testing.T) {
	for kind, want := range map[string]int{"text/event-stream": realtimeBufferBytes, "text/event-stream; charset=utf-8": realtimeBufferBytes, "application/json": copyBufferBytes, "": copyBufferBytes} {
		pool := &responseBuffers{large: &copyPool{}, realtime: eventStream(&http.Response{Header: http.Header{"Content-Type": {kind}}})}
		b := pool.Get()
		if len(b) != want {
			t.Fatalf("%q copies through %d bytes, want %d", kind, len(b), want)
		}
		pool.Put(b)
	}
	payload := bytes.Repeat([]byte("x"), 100<<10)
	var toClient, toBackend bytes.Buffer
	client, backend := &sizes{Writer: &toClient}, &sizes{Writer: &toBackend}
	u := &upgradedBody{ReadWriteCloser: pipeEnd{in: bytes.NewReader(payload), out: backend}}
	// io.Copy as the reverse proxy calls it, with a client connection that
	// has its own ReadFrom.
	if _, err := io.Copy(struct{ io.Writer }{client}, u); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(u, struct{ io.Reader }{bytes.NewReader(payload)}); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*sizes{"to the client": client, "to the backend": backend} {
		if s.largest > realtimeBufferBytes {
			t.Fatalf("%s: a write of %d bytes", name, s.largest)
		}
	}
	if !bytes.Equal(toClient.Bytes(), payload) || !bytes.Equal(toBackend.Bytes(), payload) {
		t.Fatal("bytes lost", toClient.Len(), toBackend.Len())
	}
	if u.sent.Load() != uint64(len(payload)) || u.received.Load() != uint64(len(payload)) {
		t.Fatal("counted", u.sent.Load(), u.received.Load())
	}
}
