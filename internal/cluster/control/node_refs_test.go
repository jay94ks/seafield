// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// What people type names a node; the signed payload holds its id, in the
// same canonical encoding a reducer reads.
func TestResolveNodeRefsTurnsNamesIntoIDs(t *testing.T) {
	ids := map[string]string{"jay1": "00000000000000a1", "jay2": "00000000000000a2"}
	resolve := func(ref string) (string, error) {
		if id, ok := ids[ref]; ok {
			return id, nil
		}
		for _, id := range ids {
			if id == ref {
				return id, nil
			}
		}
		return "", errors.New("no node")
	}
	check := func(action string, in, want any) {
		t.Helper()
		raw, _ := ChangeBytes(action, "u", 1, in)
		var ch Change
		if err := canonical(raw, &ch); err != nil {
			t.Fatal(err)
		}
		got, err := ResolveNodeRefs(ch, resolve)
		if err != nil {
			t.Fatal(action, err)
		}
		wantRaw, _ := ChangeBytes(action, "u", 1, want)
		var w Change
		_ = canonical(wantRaw, &w)
		if string(got.Payload) != string(w.Payload) {
			t.Fatalf("%s:\n got %s\nwant %s", action, got.Payload, w.Payload)
		}
	}
	check("cordon-node", NodeCordonChange{ID: "jay1", Reason: "<maint> & co"}, NodeCordonChange{ID: "00000000000000a1", Reason: "<maint> & co"})
	check("set-node-storage", nodestorage.Definition{Node: "jay2", ID: "data", Path: "/srv"}, nodestorage.Definition{Node: "00000000000000a2", ID: "data", Path: "/srv"})
	check("create-tun-network", tenancy.TUNDefinition{Members: []tenancy.TUNNode{{Node: "jay1"}, {Node: "00000000000000a2"}}}, tenancy.TUNDefinition{Members: []tenancy.TUNNode{{Node: "00000000000000a1"}, {Node: "00000000000000a2"}}})
	check("rotate-node-identity", NodeIdentityChange{ID: "jay1", Operation: "op"}, NodeIdentityChange{ID: "00000000000000a1", Operation: "op"})
	// A tenant's servers added and removed (lab 2026-12-03: "tenant set
	// build --nodes jay4" was refused).
	check("set-nodes", NodeChange{Tenant: "build", Add: []string{"jay2"}, Remove: []string{"jay1"}}, NodeChange{Tenant: "build", Add: []string{"00000000000000a2"}, Remove: []string{"00000000000000a1"}})
	check("begin-app", AppBegin{Tenant: "t", App: "a", DefaultNode: "jay2"}, AppBegin{Tenant: "t", App: "a", DefaultNode: "00000000000000a2"})
	// A tenant's ID is never a node.
	check("create-tenant", TenantID{ID: "jay1"}, TenantID{ID: "jay1"})
	raw, _ := ChangeBytes("cordon-node", "u", 1, NodeCordonChange{ID: "nobody"})
	var ch Change
	_ = canonical(raw, &ch)
	if _, err := ResolveNodeRefs(ch, resolve); err == nil {
		t.Fatal("an unknown name was sent")
	}
}
