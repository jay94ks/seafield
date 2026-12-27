// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/ingress"
)

// rejoinID is the id of the server that takes a removed one's name.
const rejoinID = "a91c4e7d2b5f8036"

// rejoin invites a new server under the name of a removed one, with a new id,
// key, directories and address, starts it as a gateway and makes it a voter.
// It returns its id.
func (p *prod) rejoin(name string) string {
	t, c := p.t, p.c
	t.Helper()
	n, target := c.Prepare(rejoinID)
	n.Config.Node.Name, target.Name = nodeid.Name(name), nodeid.Name(name)
	Gateway(n.ID)(n)
	i := len(c.Nodes) - 1
	c.Change(0, "invite-again", "invite-node", 0, control.NodeInvitation{Peer: target, JoinID: "join-again"})
	client, session := c.AdminSession()
	var inv membership.Invitation
	var err error
	c.Wait("invitation "+name, func() bool {
		inv, err = client.NodeInvitation(p.ctx, c.Peer(0), session, target.ID)
		return err == nil
	})
	c.startChild(n, i, inv)
	member := func() (membership.Entry, bool) {
		return c.directory(c.Nodes[0].Runtime).Entry(n.ID)
	}
	c.Wait("member ready "+name, func() bool { e, ok := member(); return ok && e.Phase == membership.Ready })
	e, _ := member()
	c.Change(0, "promote-again", "promote-node", e.Revision, control.NodeSelection{ID: n.ID})
	c.Wait("voter "+name, func() bool {
		e, ok := member()
		return ok && e.Phase == membership.Active && e.Peer.Voter && e.Job.Pending == nil
	})
	return n.ID
}

// TestDeployGatewayRejoins force-removes a dead gateway, joins a new server
// under its name and deploys the same file again: the listener starts anew on
// the new server.
func TestDeployGatewayRejoins(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	if !buildinfo.Own.Has(buildinfo.AppLostListenerV1) {
		t.Skip("needs feature 47 app-lost-listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(secondID))
	p.secondGateway()
	gone := p.c.Nodes[3].ID
	name := string(p.c.Nodes[3].Config.Node.Name)
	p.gateway = name
	version := shape{Image: "a", Second: true}
	if got := p.deploy("first", version, deployLimit); got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("first")
	if err := p.c.StopDaemon(3); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Second)
	version.Image = "b"
	began, removed := time.Now(), false
	p.tick = func() {
		if removed || time.Since(began) < time.Minute {
			return
		}
		removed = true
		client, session := p.c.AdminSession()
		plan, err := client.NodeForceRemovePlan(p.ctx, p.c.Peer(0), session, control.NodeForceQuery{Node: gone, Operation: "gone-gateway"})
		if err != nil || plan.Probe == nil {
			t.Fatalf("force remove plan: err=%v probe=%v blockers=%v", err, plan.Probe != nil, plan.Blockers)
		}
		p.c.Change(0, "gone-gateway", "force-remove-node", plan.Expected, control.NodeForceChange{ID: gone, Operation: "gone-gateway", Epoch: plan.Epoch, Probe: *plan.Probe})
	}
	if got := p.deploy("images", version, deployLimit); got != "images Succeeded" || !removed {
		p.report()
		t.Fatal(got, " removed: ", removed)
	}
	p.tick = nil

	id := p.rejoin(name)
	if id == gone || slices.Contains(prodIDs, id) {
		t.Fatal("the new server took an old id", id)
	}
	last := p.c.Nodes[len(p.c.Nodes)-1]
	host, _, _ := net.SplitHostPort(last.Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	p.c.Change(0, "gateway-again", "set-node-gateways", 0, control.NodeGatewaysChange{Node: id, External: &external})
	p.host = host
	time.Sleep(5 * time.Second)

	version.Image = "c"
	if got := p.deploy("again", version, deployLimit); got != "again Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("after the rejoin")
	p.report()
}

// TestDeployAddsAGatewayLine adds a line on a second gateway together with new
// images. The line serves a service of the server replaced first, so the wave
// there stops its originals without a report from the listener, which is sent
// once they stopped.
func TestDeployAddsAGatewayLine(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	if !buildinfo.Own.Has(buildinfo.AppSurgeNewListenerV1) {
		t.Skip("needs feature 81 app-surge-new-listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Gateway(secondID))
	p.secondGateway()
	if got := p.deploy("first", shape{Image: "a"}, deployLimit); got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
	stop := p.watch()
	if got := p.deploy("add", shape{Image: "b", Second: true, SecondService: "server"}, deployLimit); got != "add Succeeded" {
		p.report()
		t.Fatal(got)
	}
	stop()
	for k, v := range p.bad {
		t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
	first := p.host
	p.host, _, _ = net.SplitHostPort(p.c.Nodes[4].Config.Node.Listen)
	code, body := p.get(secondHost)
	for end := time.Now().Add(20 * time.Second); code != 200 && time.Now().Before(end); time.Sleep(time.Second) {
		code, body = p.get(secondHost)
	}
	p.host = first
	if code != 200 {
		t.Error("the new line answers", code, body)
	}
}
