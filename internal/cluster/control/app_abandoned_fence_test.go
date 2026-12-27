// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// An app with an address on a server removed by force goes down while a DNS
// server still in the cluster has that address open: the release is fenced
// first, so that the DNS closes, and released on a later report
// (app-abandoned-fence). Without the fence nothing would tell it to close.
func TestDownOfAnAppOnARemovedServerWithAnOpenDNSConsumer(t *testing.T) {
	downOnARemovedServer(t, "")
}

// The same with a second address, in a network no DNS serves, while the
// first one already has its fence: the second still gets its own, whichever
// of the two the reducer meets first.
func TestDownOfAnAppOnARemovedServerWithOneAddressAlreadyFenced(t *testing.T) {
	for name, attachment := range map[string]string{"the fenced one first": "other", "the fenced one second": "away"} {
		t.Run(name, func(t *testing.T) { downOnARemovedServer(t, attachment) })
	}
}

// downOnARemovedServer takes down an app whose task is on a server removed
// by force. A second attachment, when named, gives the task an address in
// another network, and the first address is fenced before the removal.
func downOnARemovedServer(t *testing.T, second string) {
	t.Helper()
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	resources, _ := f.p.Resources(f.s)
	for id, tenant := range []string{"", "tenant"} {
		for _, node := range []string{"node-a", "node-b"} {
			limit, _ := resources.Quotas.Limit(tenant, node)
			expected := limit.Revision
			limit.Revision, limit.Capacity = 0, workload.Resources{CPU: 4e9, Memory: 256 << 20}
			// Room for a task with an address in two networks.
			limit.MaxConsumers, limit.PacketQueuePackets, limit.PacketQueueBytes = 32, 64, 1<<20
			f.apply(node+"-quota-"+string(rune('0'+id)), "set-node-quota", expected, limit, state.Applied)
			resources, _ = f.p.Resources(f.s)
		}
	}
	if second != "" {
		networks, _ := f.p.Resources(f.s)
		managedDNSChange(t, f, "dns-second-network", "create-tun-network", networks.Networks.Revision(), tenancy.TUNDefinition{Tenant: "tenant", Name: "second", Members: []tenancy.TUNNode{
			{Node: "node-a", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81.1.0/24"), Gateway: netip.MustParseAddr("10.81.1.1"), MTU: 1280}}},
			{Node: "node-b", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81.2.0/24"), Gateway: netip.MustParseAddr("10.81.2.1"), MTU: 1280}}},
		}}, state.Applied)
	}
	const app = "first"
	managedDNSTaskCoreBegin(t, f, app, "10.80.2.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		s := c.Services["web"]
		s.Sfc.Node = "node-b"
		a := s.Networks["lan"]
		a.IPv4 = ""
		s.Networks["lan"] = a
		if second != "" {
			s.Networks[second] = deployment.Attachment{}
			c.Networks[second] = deployment.ComposeNetwork{External: true, Name: "second"}
		}
		c.Services["web"] = s
	})
	x := newAppScenario(t, f, app)
	x.node = b
	x.features = []buildinfo.Feature{buildinfo.AppAbandonedFenceV1}
	x.run()
	x.projectDNS()
	x.node = f.node
	if second != "" {
		fenceForTest(t, f, app, deployment.ResourceKey("task", "tenant", app, "web")+"/lan/0")
	}
	retireForTest(t, f, "node-b")
	start, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	x.start, x.commands = start, nil
	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Valid() {
		t.Fatal("plan", plan, err)
	}
	x.change("cleanup-b", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key})
	x.down("stop")
	x.closeAbandonedOriginals()
	if _, i, _ := x.view(); func() bool { _, open := i.Retirement(); return open }() {
		t.Fatal("still retiring")
	}
	x.replay()
}

// fenceForTest fences the address of endpoint, as its server does when it
// retires it.
func fenceForTest(t *testing.T, f *backupCoreFixture, app, endpoint string) {
	t.Helper()
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	var found []network.Allocation
	for _, a := range apps.network.Authority.AddressBook().Checkpoint().Allocations {
		if a.Endpoint == endpoint {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		t.Fatal("one address expected", found)
	}
	catalog, _ := f.p.Catalog(f.s)
	projection, err := f.p.ProjectResources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	n := *apps.network
	n.Authority, err = n.Authority.BeginStaticRetirement(catalog, projection.Resources.Networks, apps.entries[appKey("tenant", app)].Origin.Session.User, n.Authority.Revision(), found[0], 3)
	if err != nil {
		t.Fatal("fence", err)
	}
	apps.network = &n
	writes, code := f.p.appsCheckpoint(f.s, apps)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "mock-fence", Key: AppsKey, Expected: f.s.Object(AppsKey).Revision, Value: "mock"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
}
