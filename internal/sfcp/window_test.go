// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/quic-go/quic-go"
)

// floodBackend is a backend that sends until its connection is closed.
func floodBackend() io.ReadWriteCloser {
	out, in := io.Pipe()
	go func() {
		chunk := make([]byte, 32<<10)
		for {
			if _, err := in.Write(chunk); err != nil {
				return
			}
		}
	}()
	return flood{out}
}

type flood struct{ *io.PipeReader }

func (flood) Write(p []byte) (int, error) { return len(p), nil }

// floodPair serves flooding backend connections and a unary request.
func floodPair(t *testing.T) *Session {
	t.Helper()
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		if err := server.OnNodeDirs(func(context.Context, *Session, []byte) ([]byte, error) { return []byte(`{}`), nil }); err != nil {
			return err
		}
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			return floodBackend(), []byte(`{}`), nil
		})
	})
	return session
}

// Connections nobody reads hold their own allowance and nothing else: a
// request and a further connection pass beside them, with every connection the
// node may hold stalled too.
func TestStalledConnectionsLeaveTheSession(t *testing.T) {
	// 1023 leaves one of the connections a path takes for the download.
	for _, stalled := range []int{300, 1023} {
		session := floodPair(t)
		open := func() Stream {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			return stream
		}
		for range stalled {
			open()
		}
		// These are read fast first, so their windows grow, then stall.
		if stalled == 300 {
			for range 40 {
				if _, err := io.CopyN(io.Discard, open(), 8<<20); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(3 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if _, err := session.CallNodeDirs(ctx, []byte(`{}`)); err != nil {
			t.Fatalf("request beside %d stalled connections: %v", stalled, err)
		}
		cancel()
		done := make(chan error, 1)
		stream := open()
		go func() {
			_, err := io.CopyN(io.Discard, stream, 8<<20)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("download beside %d stalled connections: %v", stalled, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("download beside %d stalled connections did not finish", stalled)
		}
	}
}

// A public client gets one stream: a second one ends the connection, so it
// cannot leave data held in the window every member connection is given.
func TestDiscoveryConnectionHasOneStream(t *testing.T) {
	id, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewTransport(id, [32]byte{94}, func(Identity) (Peer, bool) { return Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err = server.EnableDiscovery("node-a"); err != nil {
		t.Fatal(err)
	}
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	config := self.TLS(false, func([32]byte) bool { return true })
	config.NextProtos = []string{discoveryALPN}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := quic.DialAddr(ctx, server.Addr().String(), config, discoveryConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseWithError(0, "done")
	for range 2 {
		stream, err := c.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = stream.Write([]byte{0}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-c.Context().Done():
	case <-time.After(2 * time.Second):
		t.Fatal("a second stream kept the connection")
	}
}
