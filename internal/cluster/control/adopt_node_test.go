// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func nodeAdoption(t *testing.T, d NodeAdoptionData, revision uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "nodes", OldID: d.Name, OldRevision: revision, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-node binds a joined node to a node of the old cluster by name, keeps
// the provenance on the directory and applies the old cordon under the one
// signed operation; refusals name what is missing in fixed words.
func TestAdoptNode(t *testing.T) {
	f := newBackupCore(t)
	refuse := func(name string, a exportbundle.Adoption, code, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptNodeAction, 0, a)
		if r.Code != state.NotMet || r.ReasonCode != code && !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v %q reason %q (want %q)", name, r.Code, r.ReasonCode, r.Reason, want)
		}
	}
	refuse("no such node joined", nodeAdoption(t, NodeAdoptionData{Name: "node-x"}, 3), AdoptCheckRefused, "has joined this cluster yet")
	if _, r := f.try("admin", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a", CordonReason: "no cordon, a reason"}, 3)); r.Code == state.Applied {
		t.Fatal("a reason without a cordon applied")
	}
	wrong := nodeAdoption(t, NodeAdoptionData{Name: "node-a"}, 3)
	wrong.OldID = "node-b"
	wrong.Digest = exportbundle.AdoptionDigest(wrong)
	if _, r := f.try("admin", AdoptNodeAction, 0, wrong); r.Code == state.Applied {
		t.Fatal("an old ID that is not the name applied")
	}

	a := nodeAdoption(t, NodeAdoptionData{Name: "node-a", Cordoned: true, CordonReason: "disk check"}, 3)
	f.apply("adopt-node", AdoptNodeAction, 0, a, state.Applied)
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatalf("the directory does not load: %v", err)
	}
	row, ok := d.Adoption("node-a")
	if !ok || row.OldRevision != 3 || row.ExportDigest != a.Digest || !d.Cordon("node-a").Enabled {
		t.Fatalf("adoption %+v cordon %+v", row, d.Cordon("node-a"))
	}
	// The cordon row's original is the adopt operation; its note is the old one.
	var origin UserOperation
	if err := json.Unmarshal(d.Cordons[0].Origin, &origin); err != nil {
		t.Fatal(err)
	}
	if _, data, ok := nodeAdoptOf(origin.Change); !ok || data.CordonReason != "disk check" || d.Cordons[0].Revision != 1 {
		t.Fatalf("the cordon original: %+v %v", data, ok)
	}
	refuse("the same export again", a, AdoptAlready, "already adopted")
	other := nodeAdoption(t, NodeAdoptionData{Name: "node-a"}, 4)
	refuse("another export of the node", other, AdoptExists, "another export")
	items, err := f.p.Adopted(f.s, "nodes")
	if err != nil || len(items) != 1 || items["node-a"] != (AdoptedItem{Digest: a.Digest, NewID: "node-a"}) {
		t.Fatalf("adopted nodes: %v %v", items, err)
	}

	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.Members(f.s); err != nil {
		t.Fatalf("the adopted directory does not load after a snapshot: %v", err)
	}
	// An ordinary uncordon follows; the adoption row stays valid.
	f.apply("uncordon", "uncordon-node", 1, NodeSelection{ID: "node-a"}, state.Applied)
	if d, err = f.p.Members(f.s); err != nil || d.Cordon("node-a").Enabled {
		t.Fatalf("after uncordon: %v", err)
	}
	if _, kept := d.Adoption("node-a"); !kept {
		t.Fatal("the adoption record went with the cordon")
	}
}

// A node's item may name the owner labels of its old engine resources; the
// adoption refuses a malformed list and keeps a good one with its original.
func TestAdoptNodeKeepsItsOldOwners(t *testing.T) {
	hexOf := func(b byte) string { return strings.Repeat(string("0123456789abcdef"[b]), 64) }
	owner := func(c, k byte) string { return hexOf(c) + "/" + hexOf(k) }
	f := newBackupCore(t)
	for name, owners := range map[string][]string{
		"unsorted":  {owner(1, 2), owner(1, 1)},
		"duplicate": {owner(1, 1), owner(1, 1)},
		"short":     {"abc/def"},
		"no slash":  {hexOf(1) + hexOf(2)},
		"upper":     {strings.ToUpper(owner(10, 11))},
		"too many":  make([]string, maxOldOwners+1),
	} {
		if _, r := f.try("admin", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a", OldOwners: owners}, 3)); r.Code == state.Applied {
			t.Fatalf("%s: a malformed owner list applied", name)
		}
	}
	want := []string{owner(1, 1), owner(1, 2), owner(1, 3)}
	for name, id := range map[string]string{"no old node id": "", "not an id": "node-a"} {
		if _, r := f.try("admin", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a", OldOwners: want, OldNodeID: id}, 3)); r.Code == state.Applied {
			t.Fatalf("%s: applied", name)
		}
	}
	lacking, _ := json.Marshal(NodeAdoptionData{Name: "node-a", OldOwners: want})
	if err := CheckNodeItem(lacking); err == nil || !strings.Contains(err.Error(), "node-a") {
		t.Fatal("an item without an old node id passes the check", err)
	}
	f.apply("adopt-node", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a", OldOwners: want, OldNodeID: "00000000000000a1"}, 3), state.Applied)
	got, err := f.p.AdoptedOldNodes(f.s)
	if err != nil || len(got) != 1 || !slices.Equal(got["node-a"].Owners, want) || got["node-a"].ID != "00000000000000a1" {
		t.Fatalf("old nodes %v %v", got, err)
	}
	// A Bridge of an app that was not registered from an export takes nothing over.
	if _, _, ok, err := f.p.OldBridge(f.s, "network/bridge/shop/web/lan/node-a"); ok || err != nil {
		t.Fatal("a Bridge of no adopted app", ok, err)
	}
}
