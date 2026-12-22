// SPDX-License-Identifier: Apache-2.0

package packets

import (
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

// dialer hands out pipes whose far ends the test holds.
type dialer struct {
	mu   sync.Mutex
	fars chan net.Conn
	fail int // dials to refuse before one works
	n    int
}

func newDialer() *dialer { return &dialer{fars: make(chan net.Conn, 8)} }

func (d *dialer) dial() (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	if d.fail > 0 {
		d.fail--
		return nil, errors.New("sfcd is not there")
	}
	near, far := net.Pipe()
	d.fars <- far
	return near, nil
}

func far(t *testing.T, d *dialer) net.Conn {
	t.Helper()
	select {
	case c := <-d.fars:
		t.Cleanup(func() { c.Close() })
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("no connection was made")
		return nil
	}
}

func TestFirstDialErrorIsReturnedNotRetried(t *testing.T) {
	d := newDialer()
	d.fail = 1
	if _, err := NewRedialing(d.dial, "r", 1420, nil); err == nil {
		t.Fatal("a refusal at the start must be returned")
	}
	if d.n != 1 {
		t.Fatalf("dialed %d times", d.n)
	}
}

func TestStreamIsReplacedAfterItEndsAndPacketsResume(t *testing.T) {
	d := newDialer()
	dev, err := NewRedialing(d.dial, "r", 1420, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	f1 := far(t, d)
	d.mu.Lock()
	d.fail = 2 // sfcd is still starting: two more refusals
	d.mu.Unlock()

	got := make(chan []byte, 1)
	go func() {
		bufs, sizes := [][]byte{make([]byte, 2000)}, []int{0}
		if n, err := dev.Read(bufs, sizes, 0); err == nil && n == 1 {
			got <- append([]byte(nil), bufs[0][:sizes[0]]...)
		} else {
			close(got)
		}
	}()
	time.Sleep(20 * time.Millisecond)
	f1.Close() // sfcd went away
	f2 := far(t, d)
	if _, err := f2.Write([]byte{0, 3, 'a', 'b', 'c'}); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if string(p) != "abc" {
			t.Fatalf("packet %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no packet after the stream was replaced")
	}
	// And the other way, on the new stream.
	done := make(chan []byte, 1)
	go func() {
		b := make([]byte, 5)
		n, _ := f2.Read(b)
		done <- b[:n]
	}()
	if _, err := dev.Write([][]byte{append(make([]byte, 4), 'x', 'y')}, 4); err != nil {
		t.Fatal(err)
	}
	if p := <-done; string(p) != "\x00\x02xy" {
		t.Fatalf("frame %q", p)
	}
}

func TestCloseDuringRedialReturnsAndStopsDialing(t *testing.T) {
	d := newDialer()
	dev, err := NewRedialing(d.dial, "r", 1420, nil)
	if err != nil {
		t.Fatal(err)
	}
	f1 := far(t, d)
	d.mu.Lock()
	d.fail = 1 << 20
	d.mu.Unlock()
	res := make(chan error, 1)
	go func() {
		_, err := dev.Read([][]byte{make([]byte, 100)}, []int{0}, 0)
		res <- err
	}()
	time.Sleep(20 * time.Millisecond)
	f1.Close()
	time.Sleep(300 * time.Millisecond) // it is dialing now
	dev.Close()
	select {
	case err := <-res:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a read in the redial loop did not return after Close")
	}
	d.mu.Lock()
	n := d.n
	d.mu.Unlock()
	time.Sleep(400 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.n != n {
		t.Fatal("dialing went on after Close")
	}
}

func TestAWriteOnADeadStreamFailsAndTheReaderReplacesIt(t *testing.T) {
	d := newDialer()
	dev, err := NewRedialing(d.dial, "r", 1420, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	f1 := far(t, d)
	f1.Close()
	if _, err := dev.Write([][]byte{append(make([]byte, 4), 'z')}, 4); err == nil {
		t.Fatal("a write on a dead stream must fail (the packet is lost)")
	}
	go dev.Read([][]byte{make([]byte, 100)}, []int{0}, 0)
	far(t, d) // the reader made the next stream
}
