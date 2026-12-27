// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// tryEntry is try with the entry sfcd writes: the signed command with the
// features of its change (EntryCommand), and the state kept, so the next entry
// sees what this one used.
func (f *backupCoreFixture) tryEntry(id, action string, payload any) state.Result {
	f.t.Helper()
	raw, err := ChangeBytes(action, "admin", 0, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := EntryCommand(op)
	if err != nil {
		f.t.Fatal(err)
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		f.t.Fatal(err)
	}
	f.s = next
	// sfcli reads the receipt back by the unsigned command: the lookup tries the
	// feature sets the entry may have carried and finds this one with its code.
	signed, err := op.SignedCommand()
	if err != nil {
		f.t.Fatal(err)
	}
	if got, ok := f.p.LookupOperationResult(f.s, op, signed); !ok || got.Code != r.Code || got.ReasonCode != r.ReasonCode {
		f.t.Fatalf("%s: the receipt is not found by its operation: %v %+v", id, ok, got)
	}
	return r
}

// A new cluster in standby has never planned an app, so no earlier entry named
// state-refusal-codes. Every adopt-* entry names it, and so the first one that
// is applied (the nodes come first in an import) turns the codes on: the
// harmless "already has this content" of the settings that equal the new
// cluster's defaults then reaches sfcli as ADOPT_ALREADY, which it counts as
// done, every time the import is run again. An entry refused before any applied
// one has no code (the rule reads the entries before it), and sfcli never
// counts a refusal without one as success.
func TestAdoptEntriesTurnTheRefusalCodesOn(t *testing.T) {
	f := newBackupCore(t)
	networkSession(f)
	defaultDNS := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{netpolicy.ServerEntry}, FailureKeep: DefaultDNSFailureKeep}, 1, "")
	defaultFirewall := firewallAdoption(t, FirewallAdoption{Policy: firewall.PolicyReturn}, 1, "")

	// The very first entry of the cluster: refused, and nothing earlier used the feature.
	if r := f.tryEntry("first", AdoptDNSUpstreamsAction, defaultDNS); r.Code != state.NotMet || r.ReasonCode != "" {
		t.Fatalf("the first entry of a cluster: %v code %q", r.Code, r.ReasonCode)
	}
	// An applied adoption (a node, the first kind of an import) turns the codes on.
	if r := f.tryEntry("node", AdoptNodeAction, nodeAdoption(t, NodeAdoptionData{Name: "node-a"}, 3)); r.Code != state.Applied {
		t.Fatalf("the node: %v %q", r.Code, r.Reason)
	}
	for round := 1; round <= 2; round++ { // and again: each import asks again
		for name, c := range map[string]struct {
			action string
			item   exportbundle.Adoption
		}{"dns-upstreams": {AdoptDNSUpstreamsAction, defaultDNS}, "cluster-firewall": {AdoptClusterFirewallAction, defaultFirewall}} {
			r := f.tryEntry(name+"-"+string(rune('0'+round)), c.action, c.item)
			if r.Code != state.NotMet || r.ReasonCode != AdoptAlready {
				t.Fatalf("%s, round %d: %v code %q reason %q", name, round, r.Code, r.ReasonCode, r.Reason)
			}
		}
	}
	// The same bundle with one item changed: that one is applied.
	changed := policyAdoption(t, "dns-upstreams", PolicyAdoption{Scope: "cluster", Allow: []string{"1.1.1.1:53"}, FailureKeep: DefaultDNSFailureKeep}, 2, "")
	if r := f.tryEntry("changed", AdoptDNSUpstreamsAction, changed); r.Code != state.Applied {
		t.Fatalf("the changed item: %v %q", r.Code, r.Reason)
	}
	// A refused entry writes nothing and keeps no provenance record.
	if items, err := f.p.Adopted(f.s, "dns-upstreams"); err != nil || len(items) != 1 || items["cluster"].Digest != changed.Digest {
		t.Fatalf("only the changed item is recorded as adopted: %v %v", items, err)
	}
}
