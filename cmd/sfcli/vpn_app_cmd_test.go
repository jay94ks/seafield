// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/base64"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// The VPN virtual app and client address commands end to end on a managed
// node: declare the app, reserve and list the key's address, see the refusals
// that keep a held pool, and watch `vpn key revoke` give the address back.
func TestVPNAppAddressAndRevokeEndToEnd(t *testing.T) {
	n := newCLINode(t, "lab")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	network := tenancy.TUNDefinition{Tenant: "lab", Name: "net", Members: []tenancy.TUNNode{{Node: "node", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.79.0.0/24"), Gateway: netip.MustParseAddr("10.79.0.1"), MTU: 1280}}}}}
	if r := n.Change("vpn-net", "create-tun-network", 0, network); r.Code != state.Applied {
		t.Fatal("network", r)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	n.run(0, "vpn", "key", "add", key, "--name", "phone")
	n.run(0, "-y", "--tenant", "lab", "vpn", "app", "put", "gw", "--network", "net", "--pool", "10.8.0.0/24", "--users", "admin", "--gateways", "node")
	if list := n.run(0, "--tenant", "lab", "vpn", "app", "ls"); !strings.Contains(list, "gw") || !strings.Contains(list, "10.8.0.0/24") {
		t.Fatal(list)
	}
	// A virtual app that names no real network is refused with its reason.
	var out, diag bytes.Buffer
	if code := run([]string{"-y", "--tenant", "lab", "vpn", "app", "put", "bad", "--network", "nonet", "--pool", "10.8.1.0/24", "--users", "admin", "--gateways", "node"}, &out, &diag); code == 0 || !strings.Contains(out.String()+diag.String(), "no such network") {
		t.Fatal("a virtual app on a missing network:", code, out.String(), diag.String())
	}
	n.run(0, "-y", "--tenant", "lab", "vpn", "address", "reserve", "gw", "phone")
	if list := n.run(0, "--tenant", "lab", "vpn", "address", "ls"); !strings.Contains(list, "10.8.0.2") {
		t.Fatal("the first client address is the second host:", list)
	}
	// While the key holds its address the virtual app stays.
	out.Reset()
	diag.Reset()
	if code := run([]string{"-y", "--tenant", "lab", "vpn", "app", "delete", "gw"}, &out, &diag); code == 0 || !strings.Contains(out.String()+diag.String(), "still hold") {
		t.Fatal("a virtual app with reserved addresses was deleted:", code, out.String(), diag.String())
	}
	revoked := n.run(0, "-y", "--tenant", "lab", "vpn", "key", "revoke", "phone")
	if !strings.Contains(revoked, "released") {
		t.Fatal("the revoke gives the address back:", revoked)
	}
	if list := n.run(0, "--tenant", "lab", "vpn", "address", "ls"); strings.Contains(list, "10.8.0.2") {
		t.Fatal(list)
	}
	n.run(0, "-y", "--tenant", "lab", "vpn", "app", "delete", "gw")
	// Usage errors exit 2 before anything is sent.
	n.run(2, "-y", "vpn", "app", "put", "gw", "--network", "net")
}
