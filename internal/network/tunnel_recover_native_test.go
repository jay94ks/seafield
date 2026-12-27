// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/vishvananda/netlink"
)

// TestRealBoundaryTunnelRecoverFinishesAnInterruptedCreate runs the kernel
// calls in an isolated namespace (unshare --net, SFC_KERNEL_HOST_NETNS the
// parent's, SFC_KERNEL_TEST_OWNER any owner). A Recover of an Apply creates a
// TUN that is not there, finishes the label of the TUN its own interrupted
// create left (the alias cannot be given in the call that creates it), and
// refuses and leaves alone every other device of that name.
func TestRealBoundaryTunnelRecoverFinishesAnInterruptedCreate(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("requires an isolated network namespace")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	owner := os.Getenv("SFC_KERNEL_TEST_OWNER")
	if err != nil || host == current || os.Geteuid() != 0 || owner == "" {
		t.Fatal("refusing kernel mutation outside an isolated privileged namespace", host, current, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	lo, err := netlink.LinkByName("lo")
	if err != nil || netlink.LinkSetUp(lo) != nil {
		t.Fatal("loopback", err)
	}
	spec := TunnelSpec{Schema: 1, Owner: owner, Network: "recover-boundary", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.249.25.1/32")},
		Routes:    []netip.Prefix{netip.MustParsePrefix("10.249.25.2/32")}}
	resource := reconcile.Resource{Present: true, Generation: 1, Spec: mustJSON(spec)}
	op := reconcile.Operation{ID: 1, Kind: reconcile.Apply, Phase: reconcile.Dispatched, Target: resource}
	d := &TunnelDriver{Owner: owner}
	key := "network/tun/recover"
	_, id, err := d.parameters(key, op)
	if err != nil {
		t.Fatal(err)
	}
	remove := func() {
		rm := op
		rm.Kind = reconcile.Remove
		if link, e := netlink.LinkByName(id.name); e == nil && ownTunnel(link, id) {
			if _, e = d.run(context.Background(), key, rm, true); e != nil {
				t.Error("kernel rollback", e)
			}
		}
		if link, e := netlink.LinkByName(id.name); e == nil {
			_ = netlink.LinkDel(link)
		}
	}
	t.Cleanup(remove)
	// What an interrupted create leaves: the persistent TUN, never labelled.
	leave := func() netlink.Link {
		t.Helper()
		tun := &netlink.Tuntap{LinkAttrs: netlink.LinkAttrs{Name: id.name}, Mode: netlink.TUNTAP_MODE_TUN,
			Flags: netlink.TUNTAP_NO_PI | netlink.TUNTAP_ONE_QUEUE | netlink.TUNTAP_TUN_EXCL, Queues: 1}
		if err := netlink.LinkAdd(tun); err != nil {
			t.Fatal(err)
		}
		for _, f := range tun.Fds {
			_ = f.Close()
		}
		link, err := netlink.LinkByName(id.name)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}

	// 1. No device: the same create goes again, and the device is labelled.
	if outcome, err := d.Recover(ctx, key, op); err != nil || outcome != reconcile.EffectApplied {
		t.Fatal("Recover did not create the TUN that was not there", outcome, err)
	}
	if link, err := netlink.LinkByName(id.name); err != nil || !ownTunnel(link, id) {
		t.Fatal("the created TUN is not labelled", err)
	}
	remove()
	_ = d.Close()

	// 2. The interrupted create's own device: the label is finished, the device
	// is the same one (nothing deleted, nothing made twice).
	d = &TunnelDriver{Owner: owner}
	left := leave()
	index := left.Attrs().Index
	if outcome, err := d.Recover(ctx, key, op); err != nil || outcome != reconcile.EffectApplied {
		t.Fatal("Recover did not finish the label of its own leftover", outcome, err)
	}
	link, err := netlink.LinkByName(id.name)
	if err != nil || !ownTunnel(link, id) || link.Attrs().Index != index {
		t.Fatal("the leftover was replaced instead of labelled", err)
	}
	remove()
	_ = d.Close()

	// 3. Another device of this name is never touched: another alias, an
	// address, and a fresh Execute (which is not a Recover) all refuse.
	for name, prepare := range map[string]func(netlink.Link){
		"foreign alias": func(l netlink.Link) { _ = netlink.LinkSetAlias(l, "foreign-kernel-owner") },
		"has an address": func(l netlink.Link) {
			_ = netlink.AddrAdd(l, &netlink.Addr{IPNet: &net.IPNet{IP: net.IPv4(10, 77, 0, 1), Mask: net.CIDRMask(32, 32)}})
		},
	} {
		d = &TunnelDriver{Owner: owner}
		l := leave()
		prepare(l)
		outcome, err := d.Recover(ctx, key, op)
		if !errors.Is(err, ErrKernelOwnership) || outcome != reconcile.EffectUnknown {
			t.Fatal(name, "was adopted or not refused", outcome, err)
		}
		after, e := netlink.LinkByName(id.name)
		if e != nil || after.Attrs().Index != l.Attrs().Index || ownTunnel(after, id) {
			t.Fatal(name, "was changed", e)
		}
		if e = netlink.LinkDel(after); e != nil {
			t.Fatal(e)
		}
		_ = d.Close()
	}
	d = &TunnelDriver{Owner: owner}
	l := leave()
	if _, err := d.Execute(ctx, key, op); !errors.Is(err, ErrKernelOwnership) {
		t.Fatal("a fresh Execute adopted a device it did not make", err)
	}
	if after, e := netlink.LinkByName(id.name); e != nil || after.Attrs().Index != l.Attrs().Index {
		t.Fatal("the device was changed", e)
	}
}
