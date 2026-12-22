// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// vpnSeatFixture is a two-node cluster with two virtual apps of "tenant":
// vpn (entrance node-a) and small (entrance node-a).
func vpnSeatFixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f, _ := newClusterNodes(t, 2)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster, access.ManageCredentials, access.CallService, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	tunNetwork(t, f, "net", []string{"node-a"})
	for i, app := range []VirtualAppPut{virtualApp("vpn", "10.8.0.0/24"), virtualApp("small", "10.8.1.0/29")} {
		f.apply("vapp-"+app.App, PutVirtualAppAction, uint64(i), app, state.Applied)
	}
	return f
}

func vpnSeatChange(t *testing.T, address, app string) IngressTreeChange {
	t.Helper()
	cfg, _ := json.Marshal(map[string]string{"App": app})
	ref := &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: cfg}
	return IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpRoutableSet, address, tree.RoutableValue{Kind: tree.PointUDP, Routable: ref})}}
}

// reason is the committed refusal text of a change, "" when it applies.
func (f *backupCoreFixture) vpnReason(t *testing.T, id string, expected uint64, v IngressTreeChange) (state.Code, string) {
	t.Helper()
	cmd := f.ingressCommand(t, id, expected, v)
	_, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(id, err)
	}
	return r.Code, r.Reason
}

// A udp seat serves a virtual app only when every condition holds together:
// the port permit, the tenant's own virtual app, the node being one of its
// entrances and one seat of the app per node. Each failure has its own fixed
// text, and none names a value.
func TestIngressTreeAdmitsAVPNSeatOnlyWhereAllConditionsHold(t *testing.T) {
	f := vpnSeatFixture(t)
	vpn := buildinfo.IngressVPNV1

	// 1. no port permit: the port refusal, whatever the app is.
	if code, why := f.vpnReason(t, "vs-1", 0, vpnSeatChange(t, "udp://node-a:51820", "vpn")); code != state.NotMet || why != "ingress: no port grant covers this seat" {
		t.Fatal(code, why)
	}
	for i, node := range []string{"node-a", "node-b"} {
		f.apply("vs-grant-"+node, GrantPortPermitAction, uint64(i), PortPermitChange{Tenant: "tenant", Node: node, Lo: 51820, Hi: 51830}, state.Applied)
	}
	// 2. no such virtual app of the tenant.
	if code, why := f.vpnReason(t, "vs-2", 0, vpnSeatChange(t, "udp://node-a:51820", "ghost")); code != state.NotMet || why != tree.VPNTextNoApp {
		t.Fatal(code, why)
	}
	// 3. the node is not an entrance of the app (its Gateways list node-a).
	if code, why := f.vpnReason(t, "vs-3", 0, vpnSeatChange(t, "udp://node-b:51820", "vpn")); code != state.NotMet || why != tree.VPNTextNotGateway {
		t.Fatal(code, why)
	}
	// 4. a config that names no app is invalid.
	if code, _ := f.vpnReason(t, "vs-4", 0, vpnSeatChange(t, "udp://node-a:51820", "")); code != state.Invalid {
		t.Fatal(code)
	}
	// Without the feature in the command nothing is admitted.
	f.apply("vs-5", IngressTreeChangeAction, 0, vpnSeatChange(t, "udp://node-a:51820", "vpn"), state.Invalid)
	// 5. all hold: applied.
	f.applyWithFeatures("vs-6", IngressTreeChangeAction, 0, vpnSeatChange(t, "udp://node-a:51820", "vpn"), state.Applied, l4UDP, vpn)
	b, err := f.p.IngressTree(f.s)
	if err != nil || len(b.Tree.Points) != 1 {
		t.Fatal("a stored VPN seat reads back:", b, err)
	}
	// 6. one seat of an app per node: a second port of the same app is refused.
	if code, why := f.vpnReason(t, "vs-7", b.Roots["tenant"], vpnSeatChange(t, "udp://node-a:51821", "vpn")); code != state.NotMet || why != tree.VPNTextSeatTaken {
		t.Fatal(code, why)
	}
	// ... but another app may have its own seat on the node.
	f.applyWithFeatures("vs-8", IngressTreeChangeAction, b.Roots["tenant"], vpnSeatChange(t, "udp://node-a:51822", "small"), state.Applied, l4UDP, vpn)
	// 7. the same seat set again (same app) is not a second seat.
	b, _ = f.p.IngressTree(f.s)
	f.applyWithFeatures("vs-9", IngressTreeChangeAction, b.Roots["tenant"], vpnSeatChange(t, "udp://node-a:51820", "vpn"), state.Applied, l4UDP, vpn)
	// 8. an entrance dropped later leaves the seat, and the tenant can delete it.
	changed := virtualApp("vpn", "10.8.0.0/24")
	changed.Gateways = []string{"node-b"}
	f.apply("vs-10", PutVirtualAppAction, 2, changed, state.Applied)
	if b, err = f.p.IngressTree(f.s); err != nil || len(b.Tree.Points) != 2 {
		t.Fatal("the seat stays after the entrance is dropped:", b, err)
	}
	// The node side reads the same book each time it serves seats: the dropped
	// node is no entrance any more, the tenant's other node and a missing app
	// answer for themselves.
	ent, err := f.p.VPNEntrances(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if ent.Entrance("tenant", "vpn", "node-a") != tree.VPNNotEntrance || ent.Entrance("tenant", "vpn", "node-b") != tree.VPNEntranceOK || ent.Entrance("tenant", "ghost", "node-a") != tree.VPNNoApp || ent.Entrance("other", "vpn", "node-b") != tree.VPNNoApp {
		t.Fatal("the node side's entrance answers are wrong")
	}
	remove := IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpRoutableSet, "udp://node-a:51820", tree.RoutableValue{Kind: tree.PointUDP})}}
	f.applyWithFeatures("vs-11", IngressTreeChangeAction, b.Roots["tenant"], remove, state.Applied, l4UDP, vpn)
	if b, err = f.p.IngressTree(f.s); err != nil || len(b.Tree.Points) != 1 {
		t.Fatal(b, err)
	}
}

// A VPN Routable is a udp seat's only: a tcp seat or an HTTP host refuses it.
func TestVPNRoutableIsOnlyOnAUDPSeat(t *testing.T) {
	f := vpnSeatFixture(t)
	f.apply("vt-grant", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 51820, Hi: 51830}, state.Applied)
	cfg, _ := json.Marshal(map[string]string{"App": "vpn"})
	ref := &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: cfg}
	tcp := IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpRoutableSet, "tcp://node-a:51820", tree.RoutableValue{Kind: tree.PointTCP, Routable: ref})}}
	if code, _ := f.vpnReason(t, "vt-1", 0, tcp); code != state.Invalid {
		t.Fatal("a tcp seat serves no VPN:", code)
	}
}
