// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// serveVersion answers every request on socket as an engine of API version v.
func serveVersion(t *testing.T, socket, v string) {
	t.Helper()
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Error(err)
		return
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", v)
		w.Header().Set("Ostype", "linux")
		_, _ = w.Write([]byte("OK"))
	})}
	t.Cleanup(func() { _ = s.Close() })
	go func() { _ = s.Serve(l) }()
}

func TestOpenWaitsForAnEngineThatIsNotUpYet(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "sfed.sock")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Without the wait this is the refusal that ends sfcd's start.
	if c, err := Open(ctx, "unix://"+socket, "node-a"); err == nil {
		_ = c.Close()
		t.Fatal("opened an engine that is not up")
	}
	up := make(chan struct{})
	go func() {
		defer close(up)
		time.Sleep(3 * openRetry)
		serveVersion(t, socket, "1.52")
	}()
	defer func() { <-up }()
	c, err := OpenWait(ctx, "unix://"+socket, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}

func TestOpenWaitEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*openRetry)
	defer cancel()
	started := time.Now()
	c, err := OpenWait(ctx, "unix://"+filepath.Join(t.TempDir(), "sfed.sock"), "node-a")
	if err == nil {
		_ = c.Close()
		t.Fatal("opened an engine that never came up")
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("waited %s past its context", took)
	}
}

func TestOpenWaitRefusesAnOldEngineAtOnce(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "sfed.sock")
	serveVersion(t, socket, "1.41")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := OpenWait(ctx, "unix://"+socket, "node-a"); !errors.Is(err, ErrEngineVersion) || ctx.Err() != nil {
		t.Fatalf("err=%v ctx=%v", err, ctx.Err())
	}
}
