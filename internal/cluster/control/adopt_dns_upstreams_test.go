// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// adopt-dns-upstreams replaces one record (the cluster's, with its failure
// keep, or a tenant's) through DNSUpstreams.Apply, keeps the provenance beside
// the record, and answers a second import like every setting. The cluster
// record's default is the server's own resolver, which a takeback restores.
func TestAdoptDNSUpstreams(t *testing.T) {
	f := newBackupCore(t)
	networkSession(f)
	book := func() DNSUpstreams {
		t.Helper()
		d, err := f.p.DNSUpstreams(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// The default record with the default keep is nothing to write.
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{netpolicy.ServerEntry}, FailureKeep: DefaultDNSFailureKeep}, 1, ""), "already has this content")

	first := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53", "9.9.9.9:53"}, Deny: []string{"8.8.0.0/16"}, FailureKeep: "72h"}, 3, "")
	f.apply("du-1", AdoptDNSUpstreamsAction, 0, first, state.Applied)
	if d := book(); !slices.Equal(d.Global.Allow, []string{"1.1.1.1:53", "9.9.9.9:53"}) || !slices.Equal(d.Global.Deny, []string{"8.8.0.0/16"}) || d.FailureKeep != "72h" {
		t.Fatalf("adopted cluster record: %+v", d)
	}
	if items, err := f.p.Adopted(f.s, "dns-upstreams"); err != nil || items["cluster"] != (AdoptedItem{Digest: first.Digest, NewID: "cluster"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	actionRefusal(t, f, AdoptDNSUpstreamsAction, first, "already adopted")

	// Another order is another content, replaced under Replaces.
	second := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"9.9.9.9:53", "1.1.1.1:53"}, Deny: []string{"8.8.0.0/16"}, FailureKeep: "72h"}, 5, first.Digest)
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"9.9.9.9:53"}}, 5, ""), "does not replace the adoption recorded")
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"9.9.9.9:53"}}, 2, first.Digest), "older")
	f.apply("du-2", AdoptDNSUpstreamsAction, 0, second, state.Applied)
	if d := book(); !slices.Equal(d.Global.Allow, []string{"9.9.9.9:53", "1.1.1.1:53"}) {
		t.Fatalf("the replacement kept the old order: %v", d.Global.Allow)
	}

	tenant := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "tenant/tenant", Allow: []string{"1.0.0.1:53"}}, 2, "")
	f.apply("du-3", AdoptDNSUpstreamsAction, 0, tenant, state.Applied)
	if d := book(); !slices.Equal(d.Tenants["tenant"].Allow, []string{"1.0.0.1:53"}) {
		t.Fatalf("adopted tenant record: %+v", d.Tenants)
	}
	// A tenant record takes no failure keep, an entry the cluster denies is
	// refused, and so is a private address (cluster-only).
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "tenant/tenant", Allow: []string{"10.1.1.1:53"}}, 3, tenant.Digest), "does not fit this cluster")
	if _, res := f.try("admin", AdoptDNSUpstreamsAction, 0, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "tenant/tenant", Allow: []string{"1.0.0.1:53"}, FailureKeep: "72h"}, 3, tenant.Digest)); res.Code != state.Forbidden {
		t.Fatalf("a tenant item with a failure keep: %v %q", res.Code, res.Reason)
	}
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "tenant/tenant", Allow: []string{"8.8.8.8:53"}}, 3, tenant.Digest), "does not fit this cluster")

	// A change here makes the record "changed here"; the next item over it is refused.
	d := book()
	f.apply("du-4", DNSUpstreamsAction, d.Global.Revision, DNSUpstreamsChange{Change: dnsAllow("4.4.4.4")}, state.Applied)
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}}, 6, second.Digest), "changed in this cluster")
	actionRefusal(t, f, AdoptDNSUpstreamsAction, policyRemoval("dns-upstreams", "cluster", 0, second.Digest), "changed in this cluster")
}

// A takeback returns the cluster record to the server's own resolver and the
// default keep, and the record is free for a first adoption again.
func TestDNSUpstreamsTakeback(t *testing.T) {
	f := newBackupCore(t)
	item := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}, FailureKeep: "72h"}, 3, "")
	f.apply("du-1", AdoptDNSUpstreamsAction, 0, item, state.Applied)
	f.apply("du-2", AdoptDNSUpstreamsAction, 0, policyRemoval("dns-upstreams", "cluster", 0, item.Digest), state.Applied)
	d, err := f.p.DNSUpstreams(f.s)
	if err != nil || !slices.Equal(d.Global.Allow, []string{netpolicy.ServerEntry}) || d.FailureKeep != DefaultDNSFailureKeep {
		t.Fatalf("after the takeback: %+v %v", d, err)
	}
	if items, _ := f.p.Adopted(f.s, "dns-upstreams"); len(items) != 0 {
		t.Fatalf("a taken-back record is listed: %v", items)
	}
	f.apply("du-3", AdoptDNSUpstreamsAction, 0, policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}, FailureKeep: "72h"}, 4, ""), state.Applied)
}

func TestDNSUpstreamsAdoptOriginAndEvent(t *testing.T) {
	f := newBackupCore(t)
	before := f.s
	item := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}, FailureKeep: "72h"}, 1, "")
	f.apply("du-1", AdoptDNSUpstreamsAction, 0, item, state.Applied)
	d, last, err := f.p.dnsUpstreams(f.s)
	if err != nil || last.Origin == nil || !last.valid(f.p.Cluster, d.Adopted) {
		t.Fatalf("last: %+v %v", last, err)
	}
	for name, adopted := range map[string]map[string]PolicyAdopted{"no provenance": nil, "another record": {"tenant/tenant": d.Adopted["cluster"]}} {
		if last.valid(f.p.Cluster, adopted) {
			t.Fatalf("%s: the adopt origin was accepted", name)
		}
	}
	var kinds []string
	var detail eventlog.Detail
	if err := dnsUpstreamsEvents(f.p, before, f.s, func(kind, _ string, _ eventlog.Target, x eventlog.Detail) { kinds, detail = append(kinds, kind), x }); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "dns-upstreams-changed" || !strings.Contains(detail.Reason, "+1.1.1.1:53") || !strings.Contains(detail.Reason, "failure-keep 72h") {
		t.Fatal(kinds, detail)
	}
}

func TestDNSUpstreamsSecondExportThroughTheImporter(t *testing.T) {
	f := newBackupCore(t)
	tg := &reducerTarget{t: t, f: f}
	ctx := context.Background()
	bundle := func(id string, items ...PolicyAdoption) exportbundle.Bundle {
		b := exportbundle.Bundle{ID: id}
		for i, d := range items {
			data, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			b.Items = append(b.Items, exportbundle.Item{Kind: "dns-upstreams", OldID: d.Scope, OldRevision: uint64(i + 3), Data: data})
		}
		return b
	}
	run := func(b exportbundle.Bundle) string {
		t.Helper()
		steps, err := exportbundle.Import(ctx, tg, b)
		if err != nil {
			t.Fatalf("import %s: %v (%s)", b.ID, err, stepsOf(steps))
		}
		return stepsOf(steps)
	}
	one := PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}, FailureKeep: "72h"}
	two := PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53", "9.9.9.9:53"}, FailureKeep: "72h"}
	for i, w := range []struct {
		b     exportbundle.Bundle
		steps string
	}{
		{bundle("b1", one), "adopt cluster"},
		{bundle("b1", one), "skip cluster"},
		{bundle("b2", two), "replace cluster"},
		{bundle("b3"), "remove cluster"},
		{bundle("b3"), ""},
		{bundle("b2", two), "adopt cluster"},
	} {
		if got := run(w.b); got != w.steps {
			t.Fatalf("step %d: %q, want %q", i, got, w.steps)
		}
	}
	run(bundle("b4"))
	d, _ := f.p.DNSUpstreams(f.s)
	f.apply("du-here", DNSUpstreamsAction, d.Global.Revision, DNSUpstreamsChange{Change: dnsAllow("4.4.4.4")}, state.Applied)
	if _, err := exportbundle.Import(ctx, tg, bundle("b2", two)); err == nil || !strings.Contains(err.Error(), "changed in this cluster") {
		t.Fatalf("an item over a record changed here: %v", err)
	}
}
