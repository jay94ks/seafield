// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A node publishes its seal public key with a signed "seal-key" report: only
// its own current identity key may, only with the current directory revision,
// only once per value, and no other action carries a seal key.
func TestSealKeyReportPublishesTheReportersSealKey(t *testing.T) {
	f := newNodeStorageFixture(t)
	d, _ := f.p.Members(f.s)
	self := d.Genesis
	seal := [32]byte{7}
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision + 1, Seal: &seal}, state.Forbidden) // stale or future revision
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision}, state.Forbidden)                  // no seal key
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision, Seal: &[32]byte{}}, state.Forbidden)
	f.memberReportAs(MemberReport{Action: "seal-key", Node: "ghost", Expected: d.Revision, Seal: &seal}, state.Forbidden)
	f.memberReportAs(MemberReport{Action: "observe", Node: self.ID, Expected: d.Revision, Seal: &seal}, state.Forbidden) // another action
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision, Seal: &seal}, state.Applied)

	d, _ = f.p.Members(f.s)
	key := [32]byte(f.node.Public().(ed25519.PublicKey))
	if got, ok := d.SealKey(key); !ok || got != seal {
		t.Fatalf("SealKey %x %v after the report", got, ok)
	}
	// The same value again changes nothing, so it is refused; a new value is a re-key.
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision, Seal: &seal}, state.NotMet)
	next := [32]byte{8}
	f.memberReportAs(MemberReport{Action: "seal-key", Node: self.ID, Expected: d.Revision, Seal: &next}, state.Applied)
	d, _ = f.p.Members(f.s)
	if got, _ := d.SealKey(key); got != next {
		t.Fatal("a re-key did not replace the seal key")
	}
}
