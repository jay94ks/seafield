// SPDX-License-Identifier: Apache-2.0

package fdstore

import (
	"net"
	"net/netip"
	"strings"
	"syscall"
)

// A listening socket kept in the store keeps listening while sfcd
// restarts: the kernel queues new connections (TCP backlog) or datagrams
// (UDP buffer) until the next sfcd takes the socket back, so clients wait
// instead of being refused (근본 수정 2: the ingress gateway listens
// inside sfcd).

// ListenName is the store name of a listening socket: prefix, network and
// address, with the ':' the store does not allow written as '_'.
func ListenName(prefix, network, address string) string {
	return prefix + "." + network + "." + strings.NewReplacer(":", "_", "%", "_").Replace(address)
}

// Listen returns a TCP listener on address that outlives an sfcd restart:
// the socket an earlier sfcd stored under name when there is one for the
// same address, or a new one handed to the store. Closing the listener
// leaves the stored copy listening; Forget drops it.
func Listen(name, network, address string) (net.Listener, error) {
	l, _, err := ListenKept(name, network, address)
	return l, err
}

// ListenKept is Listen that also reports whether the socket is the one an
// earlier sfcd stored (true) or a new one (false), for the log that shows
// whether a restart kept its connections.
func ListenKept(name, network, address string) (net.Listener, bool, error) {
	for _, f := range TakeFD(name) {
		l, err := net.FileListener(f)
		_ = f.Close()
		if err == nil && sameAddress(l.Addr(), address) {
			closeRest(name)
			return l, true, nil
		}
		if l != nil {
			_ = l.Close()
		}
	}
	l, err := net.Listen(network, address)
	if err != nil {
		return nil, false, err
	}
	if tl, ok := l.(*net.TCPListener); ok {
		keep(name, tl)
	}
	return l, false, nil
}

// ListenPacket is Listen for a UDP socket (QUIC): datagrams sent during the
// restart wait in the socket buffer.
func ListenPacket(name, network, address string) (net.PacketConn, error) {
	for _, f := range TakeFD(name) {
		c, err := net.FilePacketConn(f)
		_ = f.Close()
		if err == nil && sameAddress(c.LocalAddr(), address) {
			closeRest(name)
			return c, nil
		}
		if c != nil {
			_ = c.Close()
		}
	}
	c, err := net.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	if uc, ok := c.(*net.UDPConn); ok {
		keep(name, uc)
	}
	return c, nil
}

// Forget drops the socket stored under name, for a listener that is
// closed for good (its gateway was removed or changed), not for a restart.
func Forget(name string) {
	closeRest(name)
	_ = RemoveFD(name)
}

// ForgetUnused drops every inherited socket under prefix that wanted does
// not name: a listener an earlier sfcd had and this one's configuration
// no longer has would otherwise keep queuing connections nobody accepts.
func ForgetUnused(prefix string, wanted map[string]bool) {
	for _, name := range FDNames() {
		if strings.HasPrefix(name, prefix+".") && !wanted[name] {
			Forget(name)
		}
	}
}

func closeRest(name string) {
	for _, f := range TakeFD(name) {
		_ = f.Close()
	}
}

// keep hands a copy of the socket to the store; the caller keeps its own.
// Without a service manager it does nothing.
func keep(name string, c syscall.Conn) {
	if !FDStoreAvailable() {
		return
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) { _ = StoreFD(name, int(fd)) })
}

func sameAddress(a net.Addr, address string) bool {
	want, err := netip.ParseAddrPort(address)
	if err != nil {
		return false
	}
	got, err := netip.ParseAddrPort(a.String())
	return err == nil && got.Addr().Unmap() == want.Addr().Unmap() && got.Port() == want.Port()
}
