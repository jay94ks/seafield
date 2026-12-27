// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// rotate-ledger waits for every app to be quiescent, and app commands have no
// expiry path because of it: an unanswered stage or removal must hold it back.
func TestUnansweredAppCommandIsNotQuiescent(t *testing.T) {
	x := newInventoryFixture(t)
	key := x.b.Steps()[0].Key
	cmd := x.prepare(key)
	x.send(key)
	if x.a.Quiescent() {
		t.Fatal("an unanswered stage is quiescent")
	}
	x.save(x.e.Commit(x.e.Revision(), key, cmd, x.apply(cmd)))
	x.sync()
	x.keep(x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true))
	x.keep(x.a.SendRemoval(x.a.Revision(), x.f.c, "alice", key, "drain"))
	if x.a.Quiescent() {
		t.Fatal("an unanswered removal is quiescent")
	}
}
