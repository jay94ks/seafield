// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/nodestorage"
)

func TestNodesCarryOnlyTheNameAndTheCordon(t *testing.T) {
	recs, err := Nodes([]NodeFact{{Name: "b", Revision: 4}, {Name: "a", Revision: 2, Cordoned: true, Reason: "disk swap"}})
	if err != nil || len(recs) != 2 || recs[0].OldID != "a" || recs[0].OldRevision != 2 {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if string(recs[0].Data) != `{"Name":"a","Cordoned":true,"CordonReason":"disk swap"}` || string(recs[1].Data) != `{"Name":"b"}` {
		t.Fatalf("data %s / %s", recs[0].Data, recs[1].Data)
	}
}

func TestNodesRefuseOneThatIsLeaving(t *testing.T) {
	if _, err := Nodes([]NodeFact{{Name: "a", Problem: "it is being removed"}}); err == nil || !strings.Contains(err.Error(), "being removed") {
		t.Fatalf("err = %v", err)
	}
}

func TestStorageDataLeavesOutWhatTheNewClusterMakes(t *testing.T) {
	roots := []nodestorage.Root{{
		Definition: nodestorage.Definition{Node: "id-1", Key: [32]byte{7}, ID: "data1", Path: "/srv/data", Tenants: []string{"z", "a"}, CapacityBytes: 10},
		Generation: 3, Revision: 9, ArchiveDefault: true,
	}}
	recs, err := Storage(roots, map[string]string{"id-1": "node-a"})
	if err != nil || len(recs) != 1 || recs[0].OldID != "node-a/data1" || recs[0].OldRevision != 9 {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if string(recs[0].Data) != `{"Node":"node-a","ID":"data1","Path":"/srv/data","Tenants":["a","z"],"CapacityBytes":10,"ArchiveDefault":true}` {
		t.Fatalf("data %s", recs[0].Data)
	}
	for _, bad := range []string{"Key", "Generation", "Revision", "Attestation", "Closed", "Draining"} {
		if strings.Contains(string(recs[0].Data), bad) {
			t.Fatalf("%s leaked", bad)
		}
	}
}

func TestStorageRefusesDrainingClosedAndUnknownNodes(t *testing.T) {
	base := nodestorage.Root{Definition: nodestorage.Definition{Node: "id-1", ID: "d", Path: "/p"}, Revision: 1}
	names := map[string]string{"id-1": "n"}
	drain := base
	drain.Draining = true
	closed := base
	closed.Closed = &nodestorage.RootClosed{}
	for name, r := range map[string]nodestorage.Root{"draining": drain, "closed": closed} {
		if _, err := Storage([]nodestorage.Root{r}, names); err == nil {
			t.Fatalf("%s root exported", name)
		}
	}
	if _, err := Storage([]nodestorage.Root{base}, map[string]string{}); err == nil {
		t.Fatal("a root of an unknown node exported")
	}
}

// The owner labels of a node go into its item sorted and without a duplicate;
// a node without any carries no field.
func TestNodesCarryTheirOldOwnersSorted(t *testing.T) {
	recs, err := Nodes([]NodeFact{{Name: "a", ID: "00000000000000a1", Revision: 2, Owners: []string{"c/2", "c/1", "c/2"}}, {Name: "b", Revision: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if string(recs[0].Data) != `{"Name":"a","OldNodeID":"00000000000000a1","OldOwners":["c/1","c/2"]}` || string(recs[1].Data) != `{"Name":"b"}` {
		t.Fatalf("data %s / %s", recs[0].Data, recs[1].Data)
	}
}
