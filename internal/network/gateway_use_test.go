// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/vishvananda/netlink"
)

// removeGatewayUse deletes owner's counting table, if it has one.
func removeGatewayUse(owner string) error {
	c := nftConn()
	table := gatewayUseTable(owner)
	tables, err := nftRetry(func() ([]*nftables.Table, error) { return c.ListTablesOfFamily(table.Family) })
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(tables, func(t *nftables.Table) bool { return t.Name == table.Name }) {
		return nil
	}
	c.DelTable(table)
	return flushNFT(c)
}

// The counting rules on a real kernel, in an owned namespace: the loopback
// stands for a Bridge.
func TestRealBoundaryGatewayUseCount(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	lo, err := netlink.LinkByName("lo")
	if err != nil || netlink.LinkSetUp(lo) != nil {
		t.Fatal("loopback", err)
	}
	const owner = "gateway-use-test"
	t.Cleanup(func() {
		if err := removeGatewayUse(owner); err != nil {
			t.Error(err)
		}
	})
	if uses, full, err := GatewayUses(owner); err != nil || full || len(uses) != 0 {
		t.Fatal("nothing recorded without the table", uses, full, err)
	}
	if err := countDevices(owner, []string{"lo"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dial := func(address string) uint16 {
		t.Helper()
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		return uint16(l.Addr().(*net.TCPAddr).Port)
	}
	four := dial("127.0.0.1:5432")
	// A host without IPv6 checks the IPv4 half only.
	v6, err := net.Listen("tcp", "[::1]:0")
	six := err == nil
	if six {
		_ = v6.Close()
		dial("[::1]:5433")
	}
	dial("127.0.0.1:53") // DNS is not recorded
	u, err := net.Dial("udp", "127.0.0.1:123")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = u.Write([]byte("x"))
	_ = u.Close()
	want := []string{"127.0.0.1 tcp 5432", "127.0.0.1 udp 123"}
	if six {
		want = append(want, "::1 tcp 5433")
	}
	check := func(when string) {
		t.Helper()
		uses, full, err := GatewayUses(owner)
		var got []string
		for _, u := range uses {
			got = append(got, u.Container.String()+" "+u.Protocol+" "+strconv.Itoa(int(u.Port)))
		}
		if err != nil || full || !slices.Equal(got, want) {
			t.Fatal(when, four, got, full, err)
		}
	}
	check("recorded")
	// Other Bridges: the rules change, what was recorded stays.
	if err := countDevices(owner, []string{"lo", "sfc-other"}); err != nil {
		t.Fatal(err)
	}
	check("after a change")
	if err := countDevices(owner, []string{"lo", "sfc-other"}); err != nil {
		t.Fatal(err)
	}
	check("unchanged")
	// Many Bridges with names of full length, then none at all.
	many := []string{"lo"}
	for i := range 40 {
		many = append(many, fmt.Sprintf("sfc-bridge-%04d", i))
	}
	slices.Sort(many)
	written := func(devices []string) bool {
		table := gatewayUseTable(owner)
		return gatewayUseCurrent(nftConn(), table, &nftables.Chain{Name: "input", Table: table}, devices)
	}
	for _, devices := range [][]string{many, nil} {
		if written(devices) {
			t.Fatal("current before it was written", len(devices))
		}
		if err := countDevices(owner, devices); err != nil {
			t.Fatal(len(devices), err)
		}
		if !written(devices) {
			t.Fatal("not current after it was written", len(devices))
		}
		check("with another list of Bridges")
	}
}
