// SPDX-License-Identifier: Apache-2.0

package packets

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

func keypair(t *testing.T) (priv, pub [32]byte) {
	t.Helper()
	rand.Read(priv[:])
	priv[0] &= 248
	priv[31] = (priv[31] & 127) | 64
	p, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	copy(pub[:], p)
	return
}

// ip4 is a minimal IPv4 packet (header checksum is not checked by wireguard).
func ip4(src, dst [4]byte, payload []byte) []byte {
	p := make([]byte, 20+len(payload))
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	p[8], p[9] = 64, 17
	copy(p[12:], src[:])
	copy(p[16:], dst[:])
	copy(p[20:], payload)
	return p
}

func freeUDP(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback udp: %v", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// Two real wireguard-go devices, each on a packets.Device: a packet written
// at one far end comes out of the other, so the device does what a kernel TUN
// did for sfvd, with no kernel interface.
func TestWireguardRunsOverTheSocketDevice(t *testing.T) {
	privA, pubA := keypair(t)
	privB, pubB := keypair(t)
	portA, portB := freeUDP(t), freeUDP(t)

	mk := func(name string, priv [32]byte, port int, peer [32]byte, peerPort int, allowed string) (*device.Device, net.Conn) {
		near, far := net.Pipe()
		d := device.NewDevice(New(near, name, 1420), conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, name))
		cfg := fmt.Sprintf("private_key=%s\nlisten_port=%d\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=%s\npersistent_keepalive_interval=1\n",
			hex.EncodeToString(priv[:]), port, hex.EncodeToString(peer[:]), peerPort, allowed)
		if err := d.IpcSet(cfg); err != nil {
			t.Fatal(err)
		}
		if err := d.Up(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close(); far.Close() })
		return d, far
	}
	_, farA := mk("a", privA, portA, pubB, portB, "10.9.0.2/32")
	_, farB := mk("b", privB, portB, pubA, portA, "10.9.0.1/32")

	want := ip4([4]byte{10, 9, 0, 1}, [4]byte{10, 9, 0, 2}, []byte("hello over the socket device"))
	got := make(chan []byte, 1)
	go func() {
		// Frames of the keepalive probes are empty packets wireguard-go does not
		// pass up, so the first frame here is ours.
		var head [2]byte
		for {
			if _, err := readFull(farB, head[:]); err != nil {
				return
			}
			b := make([]byte, binary.BigEndian.Uint16(head[:]))
			if _, err := readFull(farB, b); err != nil {
				return
			}
			got <- b
			return
		}
	}()
	frame := append([]byte{byte(len(want) >> 8), byte(len(want))}, want...)
	deadline := time.After(10 * time.Second)
	for {
		farA.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := farA.Write(frame); err != nil {
			t.Fatalf("write to A: %v", err)
		}
		select {
		case b := <-got:
			if string(b) != string(want) {
				t.Fatalf("the packet changed on the way: %x", b)
			}
			return
		case <-time.After(300 * time.Millisecond): // the handshake may not be done yet
		case <-deadline:
			t.Fatal("no packet came out of the other device")
		}
	}
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := c.Read(b[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
