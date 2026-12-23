// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// What the kernel does with the answer the plane writes into the TUN for a
// packet too big for a relay path: a 4000-byte UDP datagram is fragmented
// locally at the TUN's MTU and its fragments carry no DF. The first datagram
// is lost (its fragments are too big for the path); the answer teaches the
// kernel the limit, and the next datagram leaves in fragments that fit it.
// It makes its own network namespace; it needs root and /dev/net/tun and is
// skipped without them, unless SFC_TEST_KERNEL is set (CI): then a missing
// environment fails, so a silent skip cannot pass for "the kernel learns it".
func TestRealBoundaryKernelLearnsTheRelayPathLimitFromTheAnswer(t *testing.T) {
	missing := ""
	switch _, err := os.Stat("/dev/net/tun"); {
	case os.Geteuid() != 0:
		missing = "not root"
	case err != nil:
		missing = "no /dev/net/tun"
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if missing == "" {
		orig, err := netns.Get()
		if err != nil {
			missing = "cannot read the network namespace: " + err.Error()
		} else {
			defer orig.Close()
			ns, err := netns.New()
			if err != nil {
				missing = "cannot create a network namespace: " + err.Error()
			} else {
				defer ns.Close()
				defer func() { _ = netns.Set(orig) }()
			}
		}
	}
	if missing != "" {
		if os.Getenv("SFC_TEST_KERNEL") != "" {
			t.Fatalf("SFC_TEST_KERNEL is set but the environment cannot run it: %s", missing)
		}
		t.Skip("kernel test environment missing: " + missing)
	}
	var err error
	const name = "sfctestpmtu0"
	link := &netlink.Tuntap{LinkAttrs: netlink.LinkAttrs{Name: name, MTU: 1500}, Mode: netlink.TUNTAP_MODE_TUN, Flags: netlink.TUNTAP_DEFAULTS | netlink.TUNTAP_NO_PI, Queues: 1}
	if err = netlink.LinkAdd(link); err != nil {
		t.Skip("cannot create a TUN here: ", err)
	}
	defer func() {
		for _, f := range link.Fds {
			f.Close()
		}
		if l, e := netlink.LinkByName(name); e == nil {
			_ = netlink.LinkDel(l)
		}
	}()
	l, err := netlink.LinkByName(name)
	if err != nil {
		t.Fatal(err)
	}
	addr, _ := netlink.ParseAddr("10.77.0.1/24")
	if err = netlink.AddrAdd(l, addr); err != nil {
		t.Fatal(err)
	}
	if err = netlink.LinkSetUp(l); err != nil {
		t.Fatal(err)
	}
	tun := link.Fds[0]
	conn, err := net.Dial("udp", "10.77.0.2:9")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const limit = 1123
	readAll := func() (sizes []int, first []byte) {
		buf := make([]byte, 65536)
		for {
			_ = tun.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
			n, err := tun.Read(buf)
			if err != nil {
				return sizes, first
			}
			if buf[0]>>4 != 4 || buf[9] != 17 {
				continue // neighbour or router chatter
			}
			if first == nil {
				first = append([]byte(nil), buf[:n]...)
			}
			sizes = append(sizes, n)
		}
	}
	if _, err = conn.Write(make([]byte, 4000)); err != nil {
		t.Fatal(err)
	}
	sizes, first := readAll()
	if len(sizes) == 0 || sizes[0] <= limit {
		t.Skipf("the kernel did not fragment at the TUN's MTU here: %v", sizes)
	}
	// The plane refuses the fragment that is too big and answers the sender.
	reply := icmpTooBigV4(first, limit)
	if reply == nil {
		t.Fatal("no answer built for a first fragment")
	}
	if _, err = tun.Write(reply); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	// The kernel took the answer for a fragment without DF: the path's limit
	// of the connected socket is the limit in the answer (IP_MTU).
	raw, err := conn.(*net.UDPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var mtu int
	var opt error
	if err = raw.Control(func(fd uintptr) { mtu, opt = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_MTU) }); err != nil || opt != nil {
		t.Fatal(err, opt)
	}
	if mtu != limit {
		t.Fatalf("the kernel's path MTU is %d, the answer said %d", mtu, limit)
	}
	// A later datagram that fits goes out, and a larger one is refused by the
	// kernel (EMSGSIZE) or leaves in fragments that fit.
	// (The answer is also reported once to the connected socket as EMSGSIZE.)
	if _, err = conn.Write(make([]byte, 1000)); errors.Is(err, syscall.EMSGSIZE) {
		_, err = conn.Write(make([]byte, 1000))
	}
	if err != nil {
		t.Fatal(err)
	}
	if sizes, _ = readAll(); len(sizes) != 1 || sizes[0] > limit {
		t.Fatalf("a datagram that fits did not leave whole: %v", sizes)
	}
	if _, err = conn.Write(make([]byte, 4000)); err == nil {
		sizes, _ = readAll()
		for _, n := range sizes {
			if n > limit {
				t.Fatalf("a fragment above the limit left: %v", sizes)
			}
		}
	}
}
