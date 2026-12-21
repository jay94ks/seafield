// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The import key book opens the cluster to an import under a new epoch each
// time, closes it again, and refuses a stale revision and a revoke of a
// closed import with a closed code. Nothing of a key is in the book.
func TestImportKeyOpenAndRevoke(t *testing.T) {
	f := newNodeStorageFixture(t)
	k, err := f.p.ImportKey(f.s)
	if err != nil || k.Open || k.Epoch != 0 || k.Revision != 0 {
		t.Fatalf("a cluster that never opened: %+v %v", k, err)
	}
	if _, r := f.try("admin", RevokeImportKeyAction, 0, ImportKeyChange{}); r.Code != state.NotMet || r.Reason == "" {
		t.Fatalf("revoke of a closed import: %v %q", r.Code, r.Reason)
	}
	before := f.s
	command := f.apply("admin", OpenImportKeyAction, 0, ImportKeyChange{}, state.Applied)
	events, err := f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()})
	if err != nil || len(events) != 1 || events[0].Kind != "import-key-opened" || events[0].Scope != "cluster" || events[0].Detail.Actor != "admin" {
		t.Fatal("import-key-opened event", events, err)
	}
	before = f.s
	if k, _ = f.p.ImportKey(f.s); !k.Open || k.Epoch != 1 || k.Revision != 1 {
		t.Fatalf("after open: %+v", k)
	}
	// Opened from a stale read: refused, nothing moves.
	if _, r := f.try("admin", OpenImportKeyAction, 0, ImportKeyChange{}); r.Code != state.NotMet {
		t.Fatalf("a stale open: %v", r.Code)
	}
	command = f.apply("admin", RevokeImportKeyAction, 1, ImportKeyChange{}, state.Applied)
	if events, err = f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()}); err != nil || len(events) != 1 || events[0].Kind != "import-key-revoked" {
		t.Fatal("import-key-revoked event", events, err)
	}
	if k, _ = f.p.ImportKey(f.s); k.Open || k.Epoch != 1 || k.Revision != 2 {
		t.Fatalf("after revoke: %+v", k)
	}
	f.apply("admin", OpenImportKeyAction, 2, ImportKeyChange{}, state.Applied)
	if k, _ = f.p.ImportKey(f.s); !k.Open || k.Epoch != 2 {
		t.Fatalf("a second opening is a new epoch: %+v", k)
	}
	raw, _ := state.Encode(f.s)
	restored, err := state.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.p.ImportKey(restored); err != nil || again != k {
		t.Fatal("a snapshot lost the import key state", err)
	}
}
