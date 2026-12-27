// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network/services"
)

// A network with DNS is deleted the way sfcli does it: DNS off, then every
// member drained at once, before the DNS instances have closed. The members
// leave on their own and the network goes away.
func TestNetworkWithDNSIsDeletedToTheEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	key := services.ManagedDNSKey("shop", "lan")
	p.c.Wait("the DNS view is published", func() bool {
		apps, err := p.c.Policy.ReadApps(p.c.State())
		if err != nil {
			return false
		}
		_, rows, _ := apps.NetworkDNS(p.c.Nodes[1].Key)
		return len(rows) == 1 && rows[0].Config.Enabled
	})
	sources, err := p.c.Policy.ManagedDNS(p.c.State())
	if err != nil {
		t.Fatal(err)
	}
	definition := sources[key].Definition
	definition.Policy.Enabled = false
	p.c.Change(0, "dns-off", "configure-network-dns", p.c.State().Object(key).Revision, definition)
	// The members' own servers publish the disabled view; the drain comes
	// while its instances are still closing.
	p.c.Wait("the DNS view is disabled", func() bool {
		apps, err := p.c.Policy.ReadApps(p.c.State())
		if err != nil {
			return false
		}
		_, rows, _ := apps.NetworkDNS(p.c.Nodes[1].Key)
		return len(rows) == 1 && !rows[0].Config.Enabled
	})
	members := func() int {
		resources, err := p.c.Policy.Resources(p.c.State())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, network := range resources.Networks.AllNetworks() {
			if network.Tenant == "shop" && network.Logical == "lan" {
				n++
			}
		}
		return n
	}
	resources, err := p.c.Policy.Resources(p.c.State())
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range resources.Networks.AllNetworks() {
		if network.Tenant == "shop" && network.Logical == "lan" {
			p.c.Change(0, "drain-"+network.Node, "drain-network", network.Revision, control.NetworkSelection{Tenant: "shop", ID: network.ID})
		}
	}
	deadline := time.Now().Add(3 * time.Minute)
	for members() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("members left after 3 minutes:", members())
		}
		time.Sleep(time.Second)
	}
}
