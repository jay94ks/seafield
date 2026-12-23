// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"

	"github.com/jay94ks/seafield/internal/logsub"
)

// listenNodeAddress opens this node's SFCP listener (Jay 2026-12-03
// 02:30–02:32 KST). With node.yaml bind, it opens bind and a failure is an
// error. Without bind it opens listen, the public endpoint; when that
// address is not on this server (a VPS whose public address is NAT'd to a
// private one, lab 2026-12-03) it opens every address on the same port
// (0.0.0.0 or ::) instead, and listen stays what the other nodes reach.
//
// An address that comes up late (a fixed address on an interface that is
// slow after boot, X3) is waited for up to listenAddressWait first, woken
// by the kernel's address events rather than polling (tech lead
// 2026-12-03), so such a server does not stay on every address.
func listenNodeAddress(ctx context.Context, address string, explicit bool, listen func(string) error) error {
	err := listen(address)
	if err == nil || explicit || !errors.Is(err, syscall.EADDRNOTAVAIL) {
		if err != nil && explicit {
			return fmt.Errorf("node.yaml bind %s: %w", address, err)
		}
		return err
	}
	err = listenAddressAppears(ctx, address, listen)
	if ctx.Err() != nil {
		// A stop is not the address staying away: open nothing else.
		return ctx.Err()
	}
	if !errors.Is(err, syscall.EADDRNOTAVAIL) {
		if err == nil {
			logsub.Infof(logsub.SFCP, "listen %s: the address came up", address)
		}
		return err
	}
	any, ok := listenAnyAddress(address)
	if !ok {
		return err
	}
	if err = listen(any); err != nil {
		return fmt.Errorf("listen %s is not on this server and %s failed: %w", address, any, err)
	}
	logsub.Infof(logsub.SFCP, "listen %s is not on this server; listening on %s on every interface (LAN and container bridges too; %s stays the public endpoint)", address, any, address)
	return nil
}

// listenAnyAddress is the unspecified address of address's family on its
// port (0.0.0.0:P or [::]:P), when address is an IP literal and port.
func listenAnyAddress(address string) (string, bool) {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || ap.Addr().IsUnspecified() {
		return "", false
	}
	any := netip.IPv4Unspecified()
	if ap.Addr().Is6() && !ap.Addr().Is4In6() {
		any = netip.IPv6Unspecified()
	}
	return netip.AddrPortFrom(any, ap.Port()).String(), true
}

// listenAddressWait is how long listenNodeAddress waits for a missing
// listen address before it opens every address.
var listenAddressWait = 30 * time.Second

// listenAddressAppears tries listen again each time an address is added
// on this server, until it no longer fails with EADDRNOTAVAIL, ctx ends or
// listenAddressWait passes (then the last EADDRNOTAVAIL).
func listenAddressAppears(ctx context.Context, address string, listen func(string) error) error {
	ctx, cancel := context.WithTimeout(ctx, listenAddressWait)
	defer cancel()
	updates := make(chan netlink.AddrUpdate, 16)
	done := make(chan struct{})
	defer close(done)
	subscribed := netlink.AddrSubscribeWithOptions(updates, done, netlink.AddrSubscribeOptions{ErrorCallback: func(error) {}}) == nil
	logsub.Warnf(logsub.SFCP, "listen %s: the address is not on this server; waiting up to %s for it", address, listenAddressWait)
	for {
		// Once after subscribing too: the address may have come up between.
		err := listen(address)
		if !errors.Is(err, syscall.EADDRNOTAVAIL) {
			return err
		}
		if !subscribed {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case u, ok := <-updates:
			if !ok {
				return err
			}
			for !u.NewAddr {
				select {
				case <-ctx.Done():
					return err
				case u, ok = <-updates:
					if !ok {
						return err
					}
				}
			}
		}
	}
}
