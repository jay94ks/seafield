// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportsnapshot"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// A real cluster's state holds no control book the export has no disposition
// for: the check would otherwise refuse it. The cluster has a tenant and
// leaves some books empty; the ones it has are listed with what is not carried.
func TestExportDispositionCoversTheBooksOfARealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := New(t, ctx, 1)
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	notes, unclassified := exportsnapshot.New(exportsnapshot.Snapshot{Policy: c.Policy, State: c.State()}).Books()
	if len(unclassified) > 0 {
		t.Fatalf("books with no disposition:\n%s", strings.Join(unclassified, "\n"))
	}
	if !strings.Contains(strings.Join(notes, "\n"), "per node, not carried") {
		t.Fatalf("notes = %v", notes)
	}
}

// The egress and DNS upstream settings a person made are items of the export,
// read from a real cluster's state: the record of the tenant and the cluster's
// failure retention.
func TestExportCarriesEgressAndDNSUpstreamSettingsOfARealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := New(t, ctx, 1)
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	c.Change(0, "egress", control.EgressAction, 0, control.EgressChange{Scope: netpolicy.Scope{Tenant: "shop"}, Change: netpolicy.Change{Deny: &netpolicy.ListDelta{Add: []string{"10.0.0.0/8"}}}})
	c.Change(0, "dns", control.DNSUpstreamsAction, 0, control.DNSUpstreamsChange{Tenant: "shop", Change: netpolicy.Change{Allow: &netpolicy.ListDelta{Add: []string{"1.1.1.1"}}}})
	c.Change(0, "fw", control.ClusterFirewallAction, 0, firewall.Delta{Policy: firewall.PolicyDrop, Add: []firewall.Rule{{Action: "allow", Proto: "tcp", Ports: "443"}}})
	src := exportsnapshot.New(exportsnapshot.Snapshot{Policy: c.Policy, State: c.State()})
	for kind, want := range map[string]string{"egress": "tenant/shop", "dns-upstreams": "tenant/shop", "cluster-firewall": "cluster"} {
		recs, err := src.List(ctx, kind)
		if err != nil {
			t.Fatal(kind, err)
		}
		found := false
		for _, r := range recs {
			found = found || r.OldID == want
		}
		if !found {
			t.Fatalf("%s: no item %s in %v", kind, want, recs)
		}
	}
}
