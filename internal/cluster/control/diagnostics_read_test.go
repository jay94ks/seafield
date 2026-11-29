// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestDiagnosticsReadDelta(t *testing.T) {
	b := DiagnosticsReadBook{Grants: []DiagnosticsReadGrant{}}
	b, err := b.Apply(0, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"jay2", "jay3"}}, {User: "ops", Nodes: []string{DiagnosticsAllNodes}}}})
	if err != nil || b.Revision != 1 || len(b.Grants) != 2 || b.Grants[0].User != "jay" {
		t.Fatalf("grant = %+v, %v", b, err)
	}
	if !b.Allows("jay", "jay2") || b.Allows("jay", "jay4") || !b.Allows("ops", "any-node") || b.Allows("other", "jay2") {
		t.Fatal("Allows wrong")
	}
	if _, err := b.Apply(0, DiagnosticsReadDelta{Revoke: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"jay2"}}}}); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err := b.Apply(1, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"jay2"}}}}); err == nil {
		t.Fatal("duplicate grant accepted")
	}
	if _, err := b.Apply(1, DiagnosticsReadDelta{Revoke: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"jay4"}}}}); err == nil {
		t.Fatal("revoking a missing pair accepted")
	}
	if _, err := b.Apply(1, DiagnosticsReadDelta{}); err == nil {
		t.Fatal("empty change accepted")
	}
	if _, err := b.Apply(1, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"b", "a"}}}}); err == nil {
		t.Fatal("unsorted nodes accepted")
	}
	b, err = b.Apply(1, DiagnosticsReadDelta{Revoke: []DiagnosticsReadGrant{{User: "jay", Nodes: []string{"jay2", "jay3"}}}})
	if err != nil || b.Revision != 2 || len(b.Grants) != 1 || b.Allows("jay", "jay2") {
		t.Fatalf("revoke = %+v, %v", b, err)
	}
	if !b.Valid() {
		t.Fatal("result invalid")
	}
}

// The book through the reducer: a system administrator grants, the grant
// lets that account read, and a stale or duplicate change is refused.
func TestDiagnosticsReadReduce(t *testing.T) {
	f := nodeShellCore(t)
	f.apply("diag-grant", DiagnosticsReadAction, 0, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "admin", Nodes: []string{"node-a"}}}}, state.Applied)
	b, err := f.p.DiagnosticsReads(f.s)
	if err != nil || b.Revision != 1 || !b.Allows("admin", "node-a") {
		t.Fatalf("book = %+v, %v", b, err)
	}
	f.apply("diag-again", DiagnosticsReadAction, 1, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "admin", Nodes: []string{"node-a"}}}}, state.ConditionFailed)
	f.apply("diag-stale", DiagnosticsReadAction, 0, DiagnosticsReadDelta{Revoke: []DiagnosticsReadGrant{{User: "admin", Nodes: []string{"node-a"}}}}, state.ConditionFailed)
	f.apply("diag-nobody", DiagnosticsReadAction, 1, DiagnosticsReadDelta{Grant: []DiagnosticsReadGrant{{User: "nobody", Nodes: []string{"node-a"}}}}, state.ConditionFailed)
	f.apply("diag-revoke", DiagnosticsReadAction, 1, DiagnosticsReadDelta{Revoke: []DiagnosticsReadGrant{{User: "admin", Nodes: []string{"node-a"}}}}, state.Applied)
	if b, _ = f.p.DiagnosticsReads(f.s); b.Revision != 2 || len(b.Grants) != 0 {
		t.Fatalf("after revoke = %+v", b)
	}
}
