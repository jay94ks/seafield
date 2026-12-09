// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"sync"
	"syscall"

	"github.com/google/nftables"
	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/logsub"
)

// nftReceiveBuffer is the netlink receive buffer of an nft connection. A
// batch asks the kernel for one ack per message, and a large isolation or
// tunnel table sends hundreds of them before sfcd reads the first; the
// default buffer (rmem_default, ~208KiB) then overflows with ENOBUFS (lab
// 2026-12-07, jay3/jay4 during a virtual bridge relayout).
const nftReceiveBuffer = 8 << 20

// nftSendBuffer is the netlink send buffer. A batch goes out in one sendmsg,
// and the kernel refuses one longer than the send buffer with EMSGSIZE
// ("message too long"): the isolation table grows with every Bridge times
// every other tenant's prefix, and passed wmem_default (~208KiB) on jay4
// once B5 added networks (lab 2026-12-07).
const nftSendBuffer = 32 << 20

// nftForceDenied logs, once, that SO_RCVBUFFORCE or SO_SNDBUFFORCE was refused.
var nftForceDenied sync.Once

// nftConn returns an nft connection whose netlink sockets get the larger
// buffers. sfcd runs as root, so the FORCE options pass rmem_max and
// wmem_max; without the capability (tests) the plain sizes up to those
// limits are used.
func nftConn() *nftables.Conn {
	c, _ := nftables.New(nftables.WithSockOptions(nftSockOptions))
	return c
}

func nftSockOptions(c *netlink.Conn) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return nil
	}
	var receive, send error
	if err := raw.Control(func(fd uintptr) {
		receive = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, nftReceiveBuffer)
		send = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUFFORCE, nftSendBuffer)
	}); err != nil || receive != nil || send != nil {
		nftForceDenied.Do(func() {
			logsub.Warnf(logsub.Network, "nft netlink: SO_RCVBUFFORCE/SO_SNDBUFFORCE refused (%v); using SO_RCVBUF/SO_SNDBUF up to rmem_max/wmem_max", errors.Join(err, receive, send))
		})
		if err != nil || receive != nil {
			_ = c.SetReadBuffer(nftReceiveBuffer)
		}
		if err != nil || send != nil {
			_ = c.SetWriteBuffer(nftSendBuffer)
		}
	}
	return nil
}

// flushNFT sends c's batch. An nft batch is one kernel transaction, so
// ENOBUFS while reading its acks only loses the acks, not half a batch: the
// caller's readback, which every caller does right after, says whether the
// batch was applied. Any other error is returned.
func flushNFT(c *nftables.Conn) error {
	if err := c.Flush(); err != nil && !errors.Is(err, syscall.ENOBUFS) {
		return err
	}
	return nil
}

// nftRetry runs a read (a dump) again when the kernel overflowed the
// receive buffer, at most three times.
func nftRetry[T any](read func() (T, error)) (T, error) {
	var (
		v   T
		err error
	)
	for range 3 {
		if v, err = read(); !errors.Is(err, syscall.ENOBUFS) {
			break
		}
	}
	return v, err
}
