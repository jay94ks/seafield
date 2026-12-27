// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/live"
)

// The receipt of an app operation names the pair the record holds, and an
// operation that wrote no pair, or that a later one replaced, has none.
func TestIntentReceipt(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept")}
	q := uploadAppItem(t, f, "item", d)
	before := f.s
	raw, err := ChangeBytes(AdoptAppAction, "admin", 0, q)
	if err != nil {
		t.Fatal(err)
	}
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: "adopt", RootRevision: f.s.Object(CommandKey(AdoptAppAction)).Revision}
	if err = json.Unmarshal(raw, &op.Change); err != nil {
		t.Fatal(err)
	}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	result := applyDownCAS(t, f, cmd, state.Applied)
	receipt, mine, err := f.p.IntentReceipt(before, f.s, op, result, 5)
	if err != nil || !mine {
		t.Fatal(mine, err)
	}
	store := live.NewReceipts(&live.MemoryBackend{})
	if err := store.Put(receipt); err != nil {
		t.Fatal(err)
	}
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	mark, _ := apps.OpOf("tenant", "kept")
	if _, evidence := store.Lookup(AppRecordKey("tenant", "kept"), mark.ID.String(), mark.Revision); evidence != live.Executed {
		t.Fatal(evidence)
	}

	other := op
	other.RequestID = "another"
	if _, mine, err := f.p.IntentReceipt(before, f.s, other, result, 5); mine || err != nil {
		t.Fatal("receipt for an operation that did not write the pair", err)
	}
	if _, mine, _ := f.p.IntentReceipt(before, f.s, op, state.Result{Code: state.NotMet}, 5); mine {
		t.Fatal("receipt for a refusal")
	}
}
