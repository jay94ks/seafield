// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestVolumesNameTheNativeDirectoryAndNothingElse(t *testing.T) {
	recs, err := Volumes([]VolumeFact{
		{Scope: volumes.Scope{Tenant: "shop", App: "web", ID: "data", Generation: 4}, Revision: 7, Node: "node-a", Native: "n-123", Retain: true, CapacityBytes: 100, Owner: "sfc-owner-1", UID: 1000, GID: 1001, Mode: 0o750},
		{Scope: volumes.Scope{Tenant: "shop", ID: "files"}, Revision: 2, Node: "node-b", Native: "n-9", Fixed: true, FixedRoot: "data1", FixedPath: "shop/files"},
		{Scope: volumes.Scope{Tenant: "shop", App: "web", ID: "gone"}, Deleted: true},
	})
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if recs[0].OldID != "shop/@tenant/files" || recs[0].OldRevision != 2 || recs[0].HasSecret {
		t.Fatalf("first = %+v", recs[0])
	}
	d := string(recs[0].Data)
	if !strings.Contains(d, `"FixedRoot":"data1"`) || !strings.Contains(d, `"FixedPath":"shop/files"`) || strings.Contains(d, "Generation") {
		t.Fatalf("data = %s", d)
	}
	m := string(recs[1].Data)
	if !strings.Contains(m, `"Owner":"sfc-owner-1"`) || !strings.Contains(m, `"UID":1000`) || !strings.Contains(m, `"GID":1001`) || !strings.Contains(m, `"Mode":488`) || strings.Contains(d, `"Owner"`) {
		t.Fatalf("managed data = %s fixed data = %s", m, d)
	}
	if _, err := Volumes([]VolumeFact{{Scope: volumes.Scope{Tenant: "t", ID: "v"}, Node: "n", Native: "x"}}); err == nil || !strings.Contains(err.Error(), "owner label") {
		t.Fatalf("a managed volume without an owner label must be refused: %v", err)
	}
}

func TestVolumesRefuseBusyAndOrphanedOnes(t *testing.T) {
	ok := VolumeFact{Scope: volumes.Scope{Tenant: "t", ID: "v"}, Node: "n", Native: "x", Owner: "o"}
	busy := ok
	busy.Busy = true
	noOwner := ok
	noOwner.Node = ""
	for name, v := range map[string]VolumeFact{"busy": busy, "orphan": noOwner} {
		if _, err := Volumes([]VolumeFact{v}); err == nil {
			t.Fatalf("%s volume exported", name)
		}
	}
}
