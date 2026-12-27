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

const secondHost = "second.example"

// secondGateway makes the fifth node a gateway too and gives shop the second domain.
func (p *prod) secondGateway() {
	t, c := p.t, p.c
	t.Helper()
	host, _, _ := net.SplitHostPort(c.Nodes[4].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateway-4", "set-node-gateways", 0, control.NodeGatewaysChange{Node: secondID, External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain-"+secondHost, control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: secondHost, Value: raw}}})
	time.Sleep(5 * time.Second)
}

// TestDeployGatewayGone deploys new images while the gateway node (3) is down.
// It reports whether the deploy ends and what it waits for, then starts the
// node again. With one gateway it comes back after away; with two the other
// keeps running.
func TestDeployGatewayGone(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for _, two := range []bool{false, true} {
		t.Run(map[bool]string{false: "one-gateway", true: "two-gateways"}[two], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			var more []Option
			if two {
				more = []Option{Gateway(secondID)}
			}
			p := newProd(t, ctx, more...)
			if two {
				p.secondGateway()
			}
			version := shape{Image: "a", Second: two}
			if got := p.deploy("first", version, deployLimit); got != "first Succeeded" {
				p.report()
				t.Fatal(got)
			}
			if err := p.c.StopDaemon(3); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Second)
			version.Image = "b"
			const away = 3 * time.Minute
			began, back := time.Now(), false
			p.tick = func() {
				if !back && time.Since(began) > away {
					back = true
					t.Log("still under way after", away, "without node 3")
					p.report()
					if err := p.c.StartDaemon(3); err != nil {
						t.Fatal(err)
					}
				}
			}
			got := p.deploy("images", version, 8*time.Minute)
			t.Log(got, "after", time.Since(began).Round(time.Second), "node 3 started again:", back)
			if !back {
				if err := p.c.StartDaemon(3); err != nil {
					t.Fatal(err)
				}
			}
			if got != "images Succeeded" {
				p.report()
				t.Fatal(got)
			}
			p.tick = nil
			p.answersAll("end")
		})
	}
}
