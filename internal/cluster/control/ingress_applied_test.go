// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func (f *backupCoreFixture) ingressApplied(key ed25519.PrivateKey, node string, revision, at uint64, want state.Code) {
	f.t.Helper()
	r := IngressAppliedReport{Schema: 1, Cluster: f.p.Cluster, Node: node, Key: [32]byte(key.Public().(ed25519.PublicKey)), Tree: revision, Epoch: f.s.ModuleEpoch(), At: at}
	r.Signature = ed25519.Sign(key, IngressAppliedReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	if admitted := f.p.AdmitModule(f.s, cmd); admitted != (want != state.Forbidden) {
		f.t.Fatal("admission", admitted, want)
	}
	if want == state.Forbidden {
		return
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != want {
		f.t.Fatal(node, revision, res.Code, want, err)
	}
	f.s = next
}

func TestIngressAppliedReports(t *testing.T) {
	f := newBackupCore(t)
	// No tree revision yet: a report of revision 1 is from the future.
	f.ingressApplied(f.node, "node-a", 1, 10, state.Forbidden)
	f.apply("it-1", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "example.com", Value: json.RawMessage(`{"Owner":{"Kind":"cluster"}}`)}}}, state.Applied)
	book, _ := f.p.IngressTree(f.s)
	tree1 := book.Revision
	if pending, err := f.p.IngressAppliedPending(f.s, tree1, []string{"node-a"}); err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	f.ingressApplied(f.node, "node-a", tree1, 10, state.Applied)
	// The same revision later changes nothing; another key may not report for node-a.
	f.ingressApplied(f.node, "node-a", tree1, 11, state.ConditionFailed)
	f.ingressApplied(f.admin, "node-a", tree1, 12, state.Forbidden)
	if pending, err := f.p.IngressAppliedPending(f.s, tree1, []string{"node-a"}); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	rows, err := f.p.IngressAppliedNodes(f.s)
	if err != nil || rows["node-a"].Tree != tree1 {
		t.Fatal(rows, err)
	}
}
