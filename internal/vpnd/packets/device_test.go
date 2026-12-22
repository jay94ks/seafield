// SPDX-License-Identifier: Apache-2.0

package packets

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

func pair(t *testing.T) (*Device, *Device) {
	t.Helper()
	a, b := net.Pipe()
	x, y := New(a, "a", 1420), New(b, "b", 1420)
	t.Cleanup(func() { x.Close(); y.Close() })
	return x, y
}

func send(d *Device, p []byte) error {
	buf := append(make([]byte, 16), p...)
	if n, err := d.Write([][]byte{buf}, 16); err != nil || n != 1 {
		return fmt.Errorf("write: %d %v", n, err)
	}
	return nil
}

func recv(t *testing.T, d *Device) []byte {
	t.Helper()
	bufs := [][]byte{make([]byte, 16+2000)}
	sizes := []int{0}
	n, err := d.Read(bufs, sizes, 16)
	if err != nil || n != 1 {
		t.Fatalf("read: %d %v", n, err)
	}
	return bufs[0][16 : 16+sizes[0]]
}

func TestPacketsCrossInBothWaysInOrder(t *testing.T) {
	x, y := pair(t)
	werr := make(chan error, 1)
	go func() {
		for i := 1; i <= 50; i++ {
			if err := send(x, bytes.Repeat([]byte{byte(i)}, i*7)); err != nil {
				werr <- err
				return
			}
		}
		werr <- nil
	}()
	for i := 1; i <= 50; i++ {
		if got := recv(t, y); !bytes.Equal(got, bytes.Repeat([]byte{byte(i)}, i*7)) {
			t.Fatalf("packet %d came out wrong (%d bytes)", i, len(got))
		}
	}
	if err := <-werr; err != nil {
		t.Fatal(err)
	}
	go send(y, []byte("back"))
	if string(recv(t, x)) != "back" {
		t.Fatal("the other way broke")
	}
}

func TestDeviceDescribesItself(t *testing.T) {
	x, _ := pair(t)
	if m, _ := x.MTU(); m != 1420 {
		t.Fatalf("mtu %d", m)
	}
	if n, _ := x.Name(); n != "a" || x.File() != nil || x.BatchSize() != 1 {
		t.Fatal("name, file or batch wrong")
	}
	if e := <-x.Events(); e != tun.EventUp {
		t.Fatalf("event %v", e)
	}
}

func TestCloseWakesABlockedReadAndTheOtherSideSeesTheEnd(t *testing.T) {
	x, y := pair(t)
	res := make(chan error, 1)
	go func() {
		_, err := x.Read([][]byte{make([]byte, 100)}, []int{0}, 0)
		res <- err
	}()
	time.Sleep(20 * time.Millisecond)
	x.Close()
	select {
	case err := <-res:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("read after close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked read did not return")
	}
	if _, err := y.Read([][]byte{make([]byte, 100)}, []int{0}, 0); err == nil {
		t.Fatal("the far side must see the end")
	}
	select {
	case <-y.Done():
	default:
		t.Fatal("the far device must report it ended")
	}
}

func TestOversizeAndEmptyFramesEndTheDevice(t *testing.T) {
	a, b := net.Pipe()
	d := New(a, "d", 1420)
	defer d.Close()
	go b.Write([]byte{0x01, 0x00}) // 256 bytes, the buffer holds 100
	if _, err := d.Read([][]byte{make([]byte, 100)}, []int{0}, 0); err == nil {
		t.Fatal("a frame larger than the buffer must be an error")
	}
	select {
	case <-d.Done():
	default:
		t.Fatal("a framing error must end the device (the stream cannot be resynchronised)")
	}
	a2, b2 := net.Pipe()
	d2 := New(a2, "e", 1420)
	defer d2.Close()
	go b2.Write([]byte{0, 0})
	if _, err := d2.Read([][]byte{make([]byte, 100)}, []int{0}, 0); err == nil {
		t.Fatal("an empty frame must be an error")
	}
}

func TestWriteRefusesWhatNoFrameCarries(t *testing.T) {
	x, _ := pair(t)
	big := make([]byte, 8+MaxPacket+1)
	if _, err := x.Write([][]byte{big}, 8); !errors.Is(err, ErrTooBig) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-x.Done():
		t.Fatal("a refused packet must not end the device")
	default:
	}
}
