// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

func TestNFTRetryRereadsAfterENOBUFS(t *testing.T) {
	calls := 0
	v, err := nftRetry(func() (int, error) {
		calls++
		if calls < 3 {
			return 0, fmt.Errorf("netlink receive: %w", syscall.ENOBUFS)
		}
		return 7, nil
	})
	if v != 7 || err != nil || calls != 3 {
		t.Fatalf("got %d, %v after %d calls", v, err, calls)
	}
	calls = 0
	if _, err = nftRetry(func() (int, error) { calls++; return 0, syscall.ENOBUFS }); !errors.Is(err, syscall.ENOBUFS) || calls != 3 {
		t.Fatalf("persistent ENOBUFS: %v after %d calls", err, calls)
	}
	calls = 0
	if _, err = nftRetry(func() (int, error) { calls++; return 0, syscall.EPERM }); !errors.Is(err, syscall.EPERM) || calls != 1 {
		t.Fatalf("other errors are not retried: %v after %d calls", err, calls)
	}
}

// A whole isolation batch goes out in one sendmsg: the socket's send buffer
// must hold it (lab 2026-12-07, jay4: "sendmsg: message too long").
func TestNFTSocketSendBufferHoldsLargeBatch(t *testing.T) {
	c, err := netlink.Dial(unix.NETLINK_NETFILTER, nil)
	if err != nil {
		t.Skipf("netlink: %v", err)
	}
	defer c.Close()
	if err := nftSockOptions(c); err != nil {
		t.Fatal(err)
	}
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var send, receive int
	var getErr error
	if err := raw.Control(func(fd uintptr) {
		send, getErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF)
		if getErr == nil {
			receive, getErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF)
		}
	}); err != nil || getErr != nil {
		t.Fatal(err, getErr)
	}
	if unix.Geteuid() != 0 {
		t.Skipf("not root: send %d receive %d (capped by wmem_max/rmem_max)", send, receive)
	}
	if send < nftSendBuffer || receive < nftReceiveBuffer {
		t.Fatalf("send buffer %d (want ≥%d), receive %d (want ≥%d)", send, nftSendBuffer, receive, nftReceiveBuffer)
	}
}
