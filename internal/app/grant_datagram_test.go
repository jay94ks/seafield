// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// bridgePair connects the gateway's datagramConn to the owner's
// datagramBridge over an in-memory stream, with a real udp echo behind the
// bridge: what the SFCP stream carries in production.
func bridgePair(t *testing.T) (gw net.Conn, echoSaw chan []byte) {
	t.Helper()
	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no udp here:", err)
	}
	t.Cleanup(func() { echo.Close() })
	echoSaw = make(chan []byte, 16)
	go func() {
		buf := make([]byte, 1<<16)
		for {
			n, from, err := echo.ReadFrom(buf)
			if err != nil {
				return
			}
			echoSaw <- append([]byte(nil), buf[:n]...)
			_, _ = echo.WriteTo(buf[:n], from)
		}
	}()
	udp, err := net.Dial("udp", echo.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	bridge := newDatagramBridge(udp)
	a, b := net.Pipe()
	// The owner's side copies the stream and the bridge both ways, as the
	// SFCP handler's returned io.ReadWriteCloser is.
	go func() { _, _ = io.Copy(bridge, b) }()
	go func() { _, _ = io.Copy(b, bridge) }()
	t.Cleanup(func() { a.Close(); b.Close(); bridge.Close() })
	return newDatagramConn(a), echoSaw
}

// Each Write reaches the backend as one datagram and each Read returns one,
// whatever the stream's chunks look like; an empty datagram survives too.
func TestGrantDatagramKeepsMessageBoundaries(t *testing.T) {
	gw, saw := bridgePair(t)
	for _, msg := range [][]byte{[]byte("a"), bytes.Repeat([]byte("x"), 1400), {}, []byte("tail")} {
		if n, err := gw.Write(msg); err != nil || n != len(msg) {
			t.Fatal(n, err)
		}
		got := <-saw
		if !bytes.Equal(got, msg) {
			t.Fatalf("the backend saw %d bytes, want %d", len(got), len(msg))
		}
		buf := make([]byte, 2000)
		_ = gw.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := gw.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], msg) {
			t.Fatalf("read back %d bytes (%v), want %d", n, err, len(msg))
		}
	}
}

// A reader with a short buffer gets the head of the datagram and the rest is
// dropped, as a udp socket does; the next datagram is still whole.
func TestGrantDatagramReadCutsToTheBuffer(t *testing.T) {
	gw, _ := bridgePair(t)
	_, _ = gw.Write([]byte("0123456789"))
	_ = gw.SetReadDeadline(time.Now().Add(2 * time.Second))
	small := make([]byte, 4)
	if n, err := gw.Read(small); err != nil || string(small[:n]) != "0123" {
		t.Fatal(n, err, string(small))
	}
	_, _ = gw.Write([]byte("next"))
	big := make([]byte, 64)
	if n, err := gw.Read(big); err != nil || string(big[:n]) != "next" {
		t.Fatal(n, err, string(big[:n]))
	}
}

// Frames split across stream writes, and several in one write, are each sent
// once and whole; the buffer is not left holding a finished frame.
func TestGrantDatagramBridgeReassemblesFrames(t *testing.T) {
	var sent [][]byte
	var mu sync.Mutex
	udp := &recordConn{on: func(p []byte) { mu.Lock(); sent = append(sent, append([]byte(nil), p...)); mu.Unlock() }}
	b := newDatagramBridge(udp)
	frame := func(s string) []byte { return append([]byte{0, byte(len(s))}, s...) }
	all := append(append(frame("one"), frame("two")...), frame("three")...)
	for i := 0; i < len(all); i++ { // one byte at a time
		if _, err := b.Write(all[i : i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Write(append(frame("four"), frame("five")...)); err != nil {
		t.Fatal(err)
	}
	want := []string{"one", "two", "three", "four", "five"}
	if len(sent) != len(want) {
		t.Fatal(len(sent), want)
	}
	for i := range want {
		if string(sent[i]) != want[i] {
			t.Fatal(i, string(sent[i]))
		}
	}
	if b.in != nil {
		t.Fatal("the buffer keeps a finished frame")
	}
}

// A datagram too big for a frame is dropped and the flow goes on.
func TestGrantDatagramOversizeIsDroppedNotFatal(t *testing.T) {
	gw, saw := bridgePair(t)
	if n, err := gw.Write(make([]byte, maxGrantDatagram+1)); err != nil || n != maxGrantDatagram+1 {
		t.Fatal(n, err)
	}
	_, _ = gw.Write([]byte("ok"))
	if got := <-saw; string(got) != "ok" {
		t.Fatalf("%d bytes", len(got))
	}
}

type recordConn struct {
	net.Conn
	on func([]byte)
}

func (r *recordConn) Write(p []byte) (int, error) { r.on(p); return len(p), nil }
func (r *recordConn) Close() error                { return nil }
