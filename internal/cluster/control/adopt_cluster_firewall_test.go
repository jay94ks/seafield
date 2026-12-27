// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/firewall"
)

func firewallItem(policy string, ports ...string) FirewallAdoption {
	d := FirewallAdoption{Policy: policy}
	for _, p := range ports {
		d.Rules = append(d.Rules, FirewallRuleAdoption{Action: "allow", Proto: "tcp", Ports: p, Comment: "rehearsal"})
	}
	return d
}

func firewallAdoption(t *testing.T, d FirewallAdoption, rev uint64, replaces string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "cluster-firewall", OldID: "cluster", OldRevision: rev, BundleID: "bundle-1", Replaces: replaces, Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func firewallRefusal(t *testing.T, f *backupCoreFixture, id string, a exportbundle.Adoption, code, want string) {
	t.Helper()
	_, res := f.try("admin", AdoptClusterFirewallAction, 0, a)
	if res.Code != state.NotMet || !strings.Contains(res.Reason, want) {
		t.Fatalf("%s: %v %q, want a refusal naming %q", id, res.Code, res.Reason, want)
	}
}

// adopt-cluster-firewall replaces the whole firewall through the ordinary
// change, keeps the provenance in the checkpoint, and answers a second import
// like every setting: replace only under Replaces, not older, unchanged; the
// same content writes nothing; an ordinary change afterwards makes it "changed
// here".
func TestAdoptClusterFirewall(t *testing.T) {
	f := newBackupCore(t)
	cluster := func() firewall.State {
		t.Helper()
		v, err := f.p.ClusterFirewall(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := firewallAdoption(t, firewallItem(firewall.PolicyDrop, "8443", "9000"), 3, "")
	f.apply("fw-1", AdoptClusterFirewallAction, 0, first, state.Applied)
	got := cluster()
	if got.Policy != firewall.PolicyDrop || len(got.Rules) != 2 || got.Revision != 1 || got.Rules[0].Comment != "rehearsal" {
		t.Fatalf("adopted firewall: %+v", got)
	}
	if items, err := f.p.Adopted(f.s, "cluster-firewall"); err != nil || items["cluster"] != (AdoptedItem{Digest: first.Digest, NewID: "cluster"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	firewallRefusal(t, f, "same again", first, AdoptAlready, "already adopted")

	// The same content under another digest writes nothing.
	same := firewallAdoption(t, firewallItem(firewall.PolicyDrop, "9000", "8443"), 4, first.Digest)
	firewallRefusal(t, f, "same content", same, AdoptAlready, "already has this content")
	if cluster().Revision != 1 {
		t.Fatal("the same content wrote a revision")
	}

	// A changed item replaces under Replaces, and not when older.
	second := firewallAdoption(t, firewallItem(firewall.PolicyReturn, "8443", "7000", "7001"), 5, first.Digest)
	firewallRefusal(t, f, "no replaces", firewallAdoption(t, firewallItem(firewall.PolicyReturn, "7000"), 5, ""), AdoptCheckRefused, "does not replace")
	firewallRefusal(t, f, "older", firewallAdoption(t, firewallItem(firewall.PolicyReturn, "7000"), 2, first.Digest), AdoptCheckRefused, "older")
	f.apply("fw-2", AdoptClusterFirewallAction, 0, second, state.Applied)
	if got := cluster(); got.Policy != firewall.PolicyReturn || len(got.Rules) != 3 || got.Revision != 2 {
		t.Fatalf("replaced firewall: %+v", got)
	}

	// An ordinary change here drops the provenance: the next item is a change
	// somebody made, whatever it names.
	f.apply("fw-admin", "set-cluster-firewall", cluster().Revision, firewall.Delta{Add: []firewall.Rule{{Action: "deny", Proto: "tcp", Ports: "23"}}}, state.Applied)
	if items, _ := f.p.Adopted(f.s, "cluster-firewall"); len(items) != 0 {
		t.Fatalf("a changed firewall is still listed: %v", items)
	}
	firewallRefusal(t, f, "changed", firewallAdoption(t, firewallItem(firewall.PolicyReturn, "1"), 6, second.Digest), AdoptCheckRefused, "changed in this cluster")
	firewallRefusal(t, f, "first on a changed one", firewallAdoption(t, firewallItem(firewall.PolicyReturn, "1"), 6, ""), AdoptCheckRefused, "changed in this cluster")
}

// An item equal to the default on an untouched firewall has nothing to write
// and must not fail on an empty change.
func TestAdoptClusterFirewallDefaultOnAnUntouchedOne(t *testing.T) {
	f := newBackupCore(t)
	firewallRefusal(t, f, "default", firewallAdoption(t, FirewallAdoption{Policy: firewall.PolicyReturn}, 1, ""), AdoptAlready, "already has this content")
	firewallRefusal(t, f, "no policy", firewallAdoption(t, FirewallAdoption{}, 1, ""), AdoptDigestMismatch, "not a cluster firewall")
}

// The rule limit is counted on the result: MaxRules rules replaced by MaxRules
// other rules is one change, not a limit hit on the way.
func TestAdoptClusterFirewallAtTheRuleLimit(t *testing.T) {
	f := newBackupCore(t)
	many := func(base int) FirewallAdoption {
		d := FirewallAdoption{Policy: firewall.PolicyDrop}
		for i := 0; i < firewall.MaxRules; i++ {
			d.Rules = append(d.Rules, FirewallRuleAdoption{Action: "allow", Proto: "tcp", Ports: fmt.Sprint(base + i)})
		}
		return d
	}
	first := firewallAdoption(t, many(1000), 1, "")
	f.apply("fw-max-1", AdoptClusterFirewallAction, 0, first, state.Applied)
	second := firewallAdoption(t, many(5000), 2, first.Digest)
	f.apply("fw-max-2", AdoptClusterFirewallAction, 0, second, state.Applied)
	if v, err := f.p.ClusterFirewall(f.s); err != nil || len(v.Rules) != firewall.MaxRules || v.Rules[0].Ports != "5000" {
		t.Fatalf("after the replacement: %d rules %v", len(v.Rules), err)
	}
	tooMany := many(9000)
	tooMany.Rules = append(tooMany.Rules, FirewallRuleAdoption{Action: "allow", Proto: "tcp", Ports: "20000"})
	firewallRefusal(t, f, "too many", firewallAdoption(t, tooMany, 3, second.Digest), AdoptCheckRefused, "does not fit this cluster")
}

// Through the real importer: first adoption, a changed item, an item that left
// (back to the default firewall), nothing to do the second time, and an item
// that comes back unless somebody changed the firewall meanwhile.
func TestClusterFirewallSecondExportThroughTheImporter(t *testing.T) {
	f := newBackupCore(t)
	tg := &reducerTarget{t: t, f: f}
	ctx := context.Background()
	bundle := func(id string, d *FirewallAdoption, rev uint64) exportbundle.Bundle {
		b := exportbundle.Bundle{ID: id}
		if d != nil {
			data, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			b.Items = append(b.Items, exportbundle.Item{Kind: "cluster-firewall", OldID: "cluster", OldRevision: rev, Data: data})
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
	one, two := firewallItem(firewall.PolicyDrop, "8443"), firewallItem(firewall.PolicyReturn, "8443", "9000")
	for i, w := range []struct {
		b     exportbundle.Bundle
		steps string
	}{
		{bundle("b1", &one, 3), "adopt cluster"},
		{bundle("b1", &one, 3), "skip cluster"},
		{bundle("b2", &two, 4), "replace cluster"},
		{bundle("b3", nil, 0), "remove cluster"},
		{bundle("b3", nil, 0), ""},
		{bundle("b2", &two, 4), "adopt cluster"},
	} {
		if got := run(w.b); got != w.steps {
			t.Fatalf("step %d: %q, want %q", i, got, w.steps)
		}
	}
	if v, _ := f.p.ClusterFirewall(f.s); v.Policy != firewall.PolicyReturn || len(v.Rules) != 2 {
		t.Fatalf("after it came back: %+v", v)
	}
	run(bundle("b4", nil, 0))
	if v, _ := f.p.ClusterFirewall(f.s); v.Policy != firewall.PolicyReturn || len(v.Rules) != 0 {
		t.Fatalf("after the takeback: %+v", v)
	}
	f.apply("fw-here", "set-cluster-firewall", mustFirewall(t, f).Revision, firewall.Delta{Add: []firewall.Rule{{Action: "deny", Proto: "tcp", Ports: "23"}}}, state.Applied)
	if _, err := exportbundle.Import(ctx, tg, bundle("b2", &two, 4)); err == nil || !strings.Contains(err.Error(), "changed in this cluster") {
		t.Fatalf("an item over a firewall changed here: %v", err)
	}
}

func mustFirewall(t *testing.T, f *backupCoreFixture) firewall.State {
	t.Helper()
	v, err := f.p.ClusterFirewall(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The verifier accepts an adopt origin only for the checkpoint an adopt command
// wrote, both ways, and an ordinary origin only for one without provenance.
func TestClusterFirewallOriginIsBoundToItsProvenance(t *testing.T) {
	item := firewallItem(firewall.PolicyDrop, "8443")
	a := firewallAdoption(t, item, 3, "")
	payload, _ := json.Marshal(a)
	state1 := firewall.NewCluster()
	state1.Policy, state1.Revision = firewall.PolicyDrop, 1
	state1.Rules, state1.NextID = []firewall.Rule{{ID: "c1", Action: "allow", Proto: "tcp", Ports: "8443", Comment: "rehearsal"}}, 2
	adopted := &ClusterFirewallAdopted{ExportDigest: a.Digest, OldID: "cluster", OldRevision: 3, Written: firewallWritten(state1)}
	adopt := Change{Schema: 1, Action: AdoptClusterFirewallAction, Payload: payload}
	ordinary := Change{Schema: 1, Action: ClusterFirewallAction, Payload: []byte(`{"Policy":"drop"}`)}

	if !clusterFirewallOrigin(adopt, adopted, state1) || !clusterFirewallOrigin(ordinary, nil, state1) {
		t.Fatal("a valid origin was refused")
	}
	if clusterFirewallOrigin(adopt, nil, state1) {
		t.Fatal("an adopt origin without provenance was accepted")
	}
	if clusterFirewallOrigin(ordinary, adopted, state1) {
		t.Fatal("an ordinary origin with provenance was accepted")
	}
	other := *adopted
	other.ExportDigest = strings.Repeat("0", 64)
	if clusterFirewallOrigin(adopt, &other, state1) {
		t.Fatal("provenance bound to another digest was accepted")
	}
	changed := state1
	changed.Policy = firewall.PolicyReturn
	if clusterFirewallOrigin(adopt, adopted, changed) {
		t.Fatal("provenance over a firewall it did not write was accepted")
	}
	back := *adopted
	back.TakenBack = true
	if clusterFirewallOrigin(adopt, &back, state1) {
		t.Fatal("a takeback flag over an item with data was accepted")
	}
	gone := a
	gone.Data = nil
	gone.Replaces = a.Digest
	gone.Digest = exportbundle.AdoptionDigest(gone)
	gonePayload, _ := json.Marshal(gone)
	takeback := Change{Schema: 1, Action: AdoptClusterFirewallAction, Payload: gonePayload}
	deflt := firewall.NewCluster()
	deflt.Revision, deflt.NextID = 2, 2
	backWritten := &ClusterFirewallAdopted{ExportDigest: a.Digest, OldID: "cluster", OldRevision: 3, Written: firewallWritten(deflt), TakenBack: true}
	if !clusterFirewallOrigin(takeback, backWritten, deflt) {
		t.Fatal("a valid takeback was refused")
	}
	notBack := *backWritten
	notBack.TakenBack = false
	if clusterFirewallOrigin(takeback, &notBack, deflt) {
		t.Fatal("an item without data over provenance that is not a takeback was accepted")
	}
	if d := clusterFirewallDelta(adopt); len(d.Add) != 1 || d.Policy != firewall.PolicyDrop {
		t.Fatalf("the event delta of an adopt origin: %+v", d)
	}
}
