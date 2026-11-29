// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

func ld(add, remove []string) *netpolicy.ListDelta {
	if add == nil && remove == nil {
		return nil
	}
	return &netpolicy.ListDelta{Add: add, Remove: remove}
}

func clusterEgress(allow, deny ListD) EgressChange {
	return EgressChange{Change: netpolicy.Change{Allow: ld(allow.Add, allow.Remove), Deny: ld(deny.Add, deny.Remove)}}
}

type ListD struct{ Add, Remove []string }

func TestClusterEgressRecord(t *testing.T) {
	f := newBackupCore(t)
	if b, err := f.p.Egress(f.s); err != nil || b.Revision != 0 || b.Cluster.Revision != 0 || len(b.Tenants) != 0 {
		t.Fatal(b, err)
	}
	f.apply("eg-1", EgressAction, 0, clusterEgress(ListD{Add: []string{"192.168.10.0/24", "Pkg.Example.org"}}, ListD{Add: []string{"1.1.1.7"}}), state.Applied)
	before := f.s
	b, err := f.p.Egress(f.s)
	if err != nil || b.Revision != 1 || b.Cluster.Revision != 1 || !slices.Equal(b.Cluster.Allow, []string{"192.168.10.0/24", "pkg.example.org"}) || !slices.Equal(b.Cluster.Deny, []string{"1.1.1.7"}) {
		t.Fatal(b, err)
	}
	// A stale revision, adding what is there, a reserved entry, an allow its
	// own deny covers and an empty change.
	f.apply("eg-2", EgressAction, 0, clusterEgress(ListD{Remove: []string{"pkg.example.org"}}, ListD{}), state.ConditionFailed)
	f.apply("eg-3", EgressAction, 1, clusterEgress(ListD{Add: []string{"pkg.example.org"}}, ListD{}), state.Invalid)
	f.apply("eg-4", EgressAction, 1, clusterEgress(ListD{Add: []string{"10.254.0.0/16"}}, ListD{}), state.Invalid)
	f.apply("eg-5", EgressAction, 1, clusterEgress(ListD{Add: []string{"1.1.1.7"}}, ListD{}), state.Invalid)
	f.apply("eg-6", EgressAction, 1, EgressChange{}, state.Invalid)
	f.apply("eg-7", EgressAction, 1, clusterEgress(ListD{Remove: []string{"pkg.example.org"}}, ListD{}), state.Applied)
	if b, err := f.p.Egress(f.s); err != nil || b.Revision != 2 || b.Cluster.Revision != 2 || !slices.Equal(b.Cluster.Allow, []string{"192.168.10.0/24"}) {
		t.Fatal(b, err)
	}
	var kinds []string
	var detail eventlog.Detail
	if err := egressEvents(f.p, before, f.s, func(kind, _ string, _ eventlog.Target, d eventlog.Detail) { kinds, detail = append(kinds, kind), d }); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "cluster-egress-changed" || detail.FromVersion != 1 || detail.ToVersion != 2 || detail.Reason != "allow -pkg.example.org" {
		t.Fatal(kinds, detail)
	}
	v, err := f.p.ReadEgress(f.s, f.session, 2, EgressQuery{})
	if err != nil || !v.Valid() || v.Revision != 2 || !v.Editable || len(v.Effective) != 1 {
		t.Fatal(v, err)
	}
}

func TestTenantEgressRecordTakesTheNetworkPermission(t *testing.T) {
	f := newBackupCore(t)
	f.apply("eg-0", EgressAction, 0, clusterEgress(ListD{}, ListD{Add: []string{"*.ads.example"}}), state.Applied)
	tenant := func(allow, deny ListD) EgressChange {
		c := clusterEgress(allow, deny)
		c.Scope = netpolicy.Scope{Tenant: "tenant"}
		return c
	}
	// The fixture session has no network permission.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("te-0", EgressAction, 0, tenant(ListD{Add: []string{"api.example.com"}}, ListD{}), state.Forbidden)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("te-1", EgressAction, 0, tenant(ListD{Add: []string{"api.example.com", "1.1.1.0/24"}}, ListD{Add: []string{"*.bad.example"}}), state.Applied)
	f.apply("te-2", EgressAction, 0, tenant(ListD{Remove: []string{"api.example.com"}}, ListD{}), state.ConditionFailed)
	f.apply("te-3", EgressAction, 2, tenant(ListD{Add: []string{"192.168.0.0/16"}}, ListD{}), state.Invalid)
	// A cluster manager is not needed, and the cluster record is not reachable
	// with the network permission alone.
	f.apply("te-4", EgressAction, 1, clusterEgress(ListD{Add: []string{"9.9.9.9"}}, ListD{}), state.Forbidden)
	book, _ := f.p.Egress(f.s)
	_, err := f.p.CheckEgressChange(f.s, book, 2, tenant(ListD{Add: []string{"x.ads.example"}}, ListD{}))
	var refused *netpolicy.Error
	if !errors.As(err, &refused) || refused.Code != "ENTRY_DENIED" || refused.DeniedBy == nil || refused.DeniedBy.Level != netpolicy.Cluster {
		t.Fatal("an allow the cluster deny covers", err)
	}
	_, err = f.p.CheckEgressChange(f.s, book, 2, tenant(ListD{Add: []string{"192.168.0.0/16"}}, ListD{}))
	if !errors.As(err, &refused) || refused.Code != "PRIVATE_ENTRY" {
		t.Fatal(err)
	}
	v, err := f.p.ReadEgress(f.s, f.session, 2, EgressQuery{Scope: netpolicy.Scope{Tenant: "tenant"}})
	if err != nil || !v.Valid() || v.Revision != 2 || !slices.Equal(v.Own.Allow, []string{"1.1.1.0/24", "api.example.com"}) || !slices.Equal(v.Own.Deny, []string{"*.bad.example"}) || len(v.Inherited.Deny) != 1 || len(v.Effective) != 2 || !v.Editable {
		t.Fatal(v, err)
	}
	// Emptying a record removes it; it starts again at revision 0.
	f.apply("te-5", EgressAction, 2, tenant(ListD{Remove: []string{"api.example.com", "1.1.1.0/24"}}, ListD{Remove: []string{"*.bad.example"}}), state.Applied)
	if b, err := f.p.Egress(f.s); err != nil || b.Revision != 3 || len(b.Tenants) != 0 {
		t.Fatal(b, err)
	}
}

func TestEgressCleanupDropsOnlyRetiredWorkspaces(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("ec-1", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "tenant"}, Change: netpolicy.Change{Allow: ld([]string{"api.example.com"}, nil)}}, state.Applied)
	users, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if writes, code := egressTenantGone(f.p, f.s, users); code != state.Applied || len(writes) != 0 {
		t.Fatal("an active workspace keeps its lists", writes, code)
	}
	if writes, code := egressTenantGone(f.p, f.s, access.Catalog{}); code != state.Applied || len(writes) == 0 {
		t.Fatal("a workspace that is gone loses its lists", writes, code)
	}
}

func TestEffectiveEgressJoinsTheLevels(t *testing.T) {
	f := newBackupCore(t)
	f.apply("ee-1", EgressAction, 0, clusterEgress(ListD{Add: []string{"192.168.10.0/24"}}, ListD{Add: []string{"*.ads.example"}}), state.Applied)
	if _, err := f.p.EffectiveEgress(f.s, netpolicy.Scope{App: "a"}); err == nil {
		t.Error("an app needs its workspace")
	}
	// An app with no document adds nothing; the cluster list still applies.
	e, err := f.p.EffectiveEgress(f.s, netpolicy.Scope{Tenant: "tenant", App: "none"})
	if err != nil || len(e.Entries) != 1 || e.Entries[0].From.Level != netpolicy.Cluster || len(e.Deny) != 1 {
		t.Fatal(e, err)
	}
	if tasks := f.p.EgressTasks(f.s, "node-a"); len(tasks) != 0 {
		t.Fatal("no Task is placed", tasks)
	}
}

// An app's view: its own list from its document (read only), the cluster
// and workspace lists inherited, and the joined result.
func TestReadEgressOfAnApp(t *testing.T) {
	raw := fmt.Sprintf("services:\n  debug:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.40, aliases: [debug]}}\n    x-sfc: {node: node-a}\nnetworks:\n  lan: {external: true, name: services}\nx-sfc: {egress: [api.example.com, 9.9.9.9]}\n", strings.Repeat("a", 64))
	f, app := standaloneLogsFixture(t, "temp", raw)
	f.apply("ea-1", EgressAction, 0, clusterEgress(ListD{Add: []string{"1.1.1.0/24"}}, ListD{Add: []string{"9.9.9.9"}}), state.Applied)
	v, err := f.p.ReadEgress(f.s, f.session, 2, EgressQuery{Scope: netpolicy.Scope{Tenant: "tenant", App: app}})
	if err != nil || !v.Valid() || v.Editable || v.Revision != 0 || !slices.Equal(v.Own.Allow, []string{"9.9.9.9", "api.example.com"}) && !slices.Equal(v.Own.Allow, []string{"api.example.com", "9.9.9.9"}) {
		t.Fatal(v, err)
	}
	if len(v.Inherited.Allow) != 1 || len(v.Inherited.Deny) != 1 || len(v.Effective) != 2 || len(v.Removed) != 1 || v.Removed[0].DeniedBy.Level != netpolicy.Cluster {
		t.Fatal(v)
	}
	if _, err := f.p.ReadEgress(f.s, f.session, 2, EgressQuery{Scope: netpolicy.Scope{Tenant: "tenant", App: "missing"}}); err == nil {
		t.Error("unknown app read")
	}
	if _, err := f.p.ReadEgress(f.s, f.session, 2, EgressQuery{Scope: netpolicy.Scope{App: app}}); err == nil {
		t.Error("app without its workspace read")
	}
	v.Editable = true
	if v.Valid() {
		t.Error("editable app view accepted")
	}
}

// A cluster app's own list (sfc-web): a cluster manager edits it, it takes
// single public addresses and domains, the cluster's denies bind it and the
// cluster's allow list does not. Empty, it is automatic.
func TestClusterAppEgressRecord(t *testing.T) {
	f := newBackupCore(t)
	web := netpolicy.Scope{App: "web"}
	if eff, set, err := f.p.ClusterAppEgress(f.s, "web"); err != nil || set || len(eff.Entries) != 0 {
		t.Fatal("unset is automatic", eff, set, err)
	}
	v, err := f.p.ReadEgress(f.s, f.session, 1, EgressQuery{Scope: web})
	if err != nil || !v.Valid() || !v.Automatic || !v.Editable || v.Revision != 0 {
		t.Fatal(v, err)
	}
	f.apply("ca-0", EgressAction, 0, clusterEgress(ListD{Add: []string{"1.1.1.0/24"}}, ListD{Add: []string{"*.ads.example"}}), state.Applied)
	app := func(allow, deny ListD) EgressChange {
		c := clusterEgress(allow, deny)
		c.Scope = web
		return c
	}
	f.apply("ca-1", EgressAction, 0, app(ListD{Add: []string{"api.anthropic.com", "104.16.0.1"}}, ListD{}), state.Applied)
	// A range, a private address, a deny list, a denied domain, an unknown
	// cluster app and an app with a tenant.
	f.apply("ca-2", EgressAction, 2, app(ListD{Add: []string{"104.16.0.0/24"}}, ListD{}), state.Invalid)
	f.apply("ca-3", EgressAction, 2, app(ListD{Add: []string{"192.168.1.10"}}, ListD{}), state.Invalid)
	f.apply("ca-4", EgressAction, 2, app(ListD{}, ListD{Add: []string{"9.9.9.9"}}), state.Invalid)
	f.apply("ca-5", EgressAction, 2, app(ListD{Add: []string{"x.ads.example"}}, ListD{}), state.Invalid)
	f.apply("ca-6", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{App: "nope"}, Change: netpolicy.Change{Allow: ld([]string{"1.1.1.1"}, nil)}}, state.Invalid)
	book, _ := f.p.Egress(f.s)
	if _, err := f.p.CheckEgressChange(f.s, book, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "tenant", App: "web"}, Change: netpolicy.Change{Allow: ld([]string{"1.1.1.1"}, nil)}}); err == nil {
		t.Error("a workspace app's list is its app.yaml")
	}
	eff, set, err := f.p.ClusterAppEgress(f.s, "web")
	if err != nil || !set || len(eff.Entries) != 2 || len(eff.Deny) != 1 {
		t.Fatal("the app's list and the cluster's denies, not its allows", eff, set, err)
	}
	for _, e := range eff.Entries {
		if e.From.Level != netpolicy.App {
			t.Fatal(e)
		}
	}
	if _, _, err := f.p.ClusterAppEgress(f.s, "nope"); err == nil {
		t.Error("an unknown cluster app")
	}
	v, err = f.p.ReadEgress(f.s, f.session, 3, EgressQuery{Scope: web})
	if err != nil || !v.Valid() || v.Automatic || !v.Editable || v.Revision != 2 || len(v.Own.Allow) != 2 || len(v.Inherited.Allow) != 0 || len(v.Inherited.Deny) != 1 {
		t.Fatal(v, err)
	}
	// The network permission alone does not reach it.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("ca-8", EgressAction, 2, app(ListD{Remove: []string{"104.16.0.1"}}, ListD{}), state.Forbidden)
	if v, err := f.p.ReadEgress(f.s, f.session, 3, EgressQuery{Scope: web}); err != nil || v.Editable {
		t.Fatal(v, err)
	}
	// A workspace that is gone leaves it alone.
	users, _ := f.p.Catalog(f.s)
	if writes, code := egressTenantGone(f.p, f.s, users); code != state.Applied || len(writes) != 0 {
		t.Fatal(writes, code)
	}
	v.Automatic = true
	if v.Valid() {
		t.Error("automatic with entries accepted")
	}
}
