// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bytes"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testSpool(t *testing.T, connCap, nodeCap int64) (*spoolStore, *spoolConn) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "spool")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "left-over"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := openSpoolStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("files left over: %d", len(left))
	}
	return store, newSpoolConn(store, "test", connCap, nodeCap)
}

// A receiver that waits gets every byte in order, the sender stops at the
// connection's limit, and no file has a name.
func TestSpoolHoldsUpToTheLimitInOrder(t *testing.T) {
	store, conn := testSpool(t, 64<<10, 1<<20)
	data := make([]byte, 512<<10)
	rand.New(rand.NewSource(1)).Read(data)
	body := spoolBody(conn, io.NopCloser(bytes.NewReader(data)))
	deadline := time.Now().Add(5 * time.Second)
	for store.used.Load() < 64<<10 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if used := store.used.Load(); used != 64<<10 {
		t.Fatalf("used %d, want the connection's 64 KiB", used)
	}
	if left, _ := os.ReadDir(store.dir); len(left) != 0 {
		t.Fatalf("spool files keep a name: %d", len(left))
	}
	got, err := io.ReadAll(body)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
	if used := store.used.Load(); used != 0 {
		t.Fatalf("an empty file still holds %d", used)
	}
	if err = body.Close(); err != nil || store.used.Load() != 0 {
		t.Fatalf("close: %v, used %d", err, store.used.Load())
	}
}

// The node's limit is shared: a second connection gets no disk, and goes on
// as its receiver takes.
func TestSpoolSharesTheNodeLimit(t *testing.T) {
	store, first := testSpool(t, 64<<10, 64<<10)
	full := spoolBody(first, io.NopCloser(bytes.NewReader(make([]byte, 256<<10))))
	defer full.Close()
	for store.used.Load() < 64<<10 {
		time.Sleep(10 * time.Millisecond)
	}
	second := spoolBody(newSpoolConn(store, "second", 64<<10, 64<<10), io.NopCloser(bytes.NewReader(make([]byte, 128<<10))))
	defer second.Close()
	got, err := io.ReadAll(second)
	if err != nil || len(got) != 128<<10 {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
}

// Both directions share the file, and a half close follows what is queued.
func TestSpoolUpgradeBothDirections(t *testing.T) {
	_, conn := testSpool(t, 64<<10, 1<<20)
	backend := &halfPipe{read: bytes.NewReader(bytes.Repeat([]byte("d"), 40<<10)), hold: make(chan struct{})}
	u := spoolUpgrade(conn, backend)
	sent := make(chan error, 1)
	data := make([]byte, 32<<10)
	rand.New(rand.NewSource(2)).Read(data)
	go func() {
		if _, err := u.Write(data); err != nil {
			sent <- err
			return
		}
		sent <- u.CloseWrite()
	}()
	time.Sleep(100 * time.Millisecond)
	close(backend.hold)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backend.got.Bytes(), data) || !backend.half {
		t.Fatalf("backend got %d bytes, half close %v", backend.got.Len(), backend.half)
	}
	got, err := io.ReadAll(u)
	if err != nil || len(got) != 40<<10 {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
	if err = u.Close(); err != nil {
		t.Fatal(err)
	}
}

type halfPipe struct {
	read *bytes.Reader
	hold chan struct{}
	got  bytes.Buffer
	half bool
}

func (p *halfPipe) Read(b []byte) (int, error) { return p.read.Read(b) }
func (p *halfPipe) Write(b []byte) (int, error) {
	<-p.hold
	return p.got.Write(b)
}
func (p *halfPipe) Close() error      { return nil }
func (p *halfPipe) CloseWrite() error { p.half = true; return nil }
