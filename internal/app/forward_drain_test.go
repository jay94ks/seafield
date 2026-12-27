// SPDX-License-Identifier: Apache-2.0

package app

import (
	"io"
	"net"
	"testing"
	"time"
)

// forwarded is a forwarded connection whose backend answers after delay, and
// the gateway's read of that answer.
func forwarded(t *testing.T, s *forwardSet, delay time.Duration) <-chan string {
	t.Helper()
	near, backend := net.Pipe()
	c, ok := s.add(near)
	if !ok {
		t.Fatal("not taken")
	}
	t.Cleanup(func() { _ = c.Close(); _ = backend.Close() })
	go func() {
		if _, err := io.ReadFull(backend, make([]byte, 3)); err != nil {
			return
		}
		time.Sleep(delay)
		_, _ = backend.Write([]byte("answer"))
	}()
	got := make(chan string, 1)
	go func() {
		b := make([]byte, 6)
		_, _ = io.ReadFull(c, b)
		got <- string(b)
	}()
	if _, err := c.Write([]byte("ask")); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestForwardDrainLetsARequestInProgressFinish(t *testing.T) {
	s := &forwardSet{}
	got := forwarded(t, s, time.Second)
	began := time.Now()
	waited, cut := s.drain(forwardDrainLimit)
	if waited != 1 || cut != 0 {
		t.Fatal(waited, cut)
	}
	if a := <-got; a != "answer" {
		t.Fatalf("%q", a)
	}
	if took := time.Since(began); took < time.Second || took >= forwardDrainLimit {
		t.Fatal(took)
	}
	if _, ok := s.add(nil); ok {
		t.Fatal("a new connection was taken while stopping")
	}
}

func TestForwardDrainCutsALongRequestAtTheLimit(t *testing.T) {
	s := &forwardSet{}
	forwarded(t, s, 30*time.Second)
	began := time.Now()
	if _, cut := s.drain(forwardDrainLimit); cut != 1 {
		t.Fatal(cut)
	}
	if took := time.Since(began); took < forwardDrainLimit || took > forwardDrainLimit+time.Second {
		t.Fatal(took)
	}
}

func TestForwardDrainDoesNotWaitForIdleConnections(t *testing.T) {
	s := &forwardSet{}
	got := forwarded(t, s, 0)
	<-got
	time.Sleep(2 * forwardQuiet)
	began := time.Now()
	if waited, cut := s.drain(forwardDrainLimit); waited != 0 || cut != 0 {
		t.Fatal(waited, cut)
	}
	if took := time.Since(began); took > 100*time.Millisecond {
		t.Fatal(took)
	}
}

// A connection its gateway already closed does not hold up the stop.
func TestForwardDrainDoesNotWaitForAGonePeer(t *testing.T) {
	s := &forwardSet{}
	near, backend := net.Pipe()
	defer backend.Close()
	c, _ := s.add(near)
	_ = c.Close()
	began := time.Now()
	if waited, cut := s.drain(forwardDrainLimit); waited != 0 || cut != 0 || time.Since(began) > forwardQuiet {
		t.Fatal(waited, cut, time.Since(began))
	}
}
