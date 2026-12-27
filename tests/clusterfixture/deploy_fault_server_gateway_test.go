// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// TestDeployServerGateway deploys with a task node (1) as a second gateway.
func TestDeployServerGateway(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(prodIDs[1]))
	c := p.c
	host, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateway-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: prodIDs[1], External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain-"+secondHost, control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: secondHost, Value: raw}}})
	time.Sleep(5 * time.Second)
	started := time.Now()
	got := p.deploy("first", shape{Image: "a", ServerGateway: true}, deployLimit)
	t.Log(got, "after", time.Since(started).Round(time.Second))
	if got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
}
