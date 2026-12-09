// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// A full policy change list folds its oldest changes into Base, and Base
// replayed with the kept changes is the same policy (근본 수정 6).
func TestNodeShellChangesFoldIntoBase(t *testing.T) {
	var changes []UserOperation
	policy := access.DefaultNodeShellPolicy()
	for i := 0; i < maxNodeShellRecords; i++ {
		raw, _ := json.Marshal(NodeShellPolicyChange{Enabled: i%2 == 0, MaxSessions: 1 + i%4, IdleSeconds: 300 + i%7})
		op := UserOperation{Change: Change{Action: "set-node-shell-policy", Expected: policy.Revision, Payload: raw}}
		next, err := nodeShellPolicyChange(policy, op.Change)
		if err != nil {
			t.Fatal(i, err)
		}
		policy, changes = next, append(changes, op)
	}
	base, kept := foldNodeShellChanges(nil, changes)
	if base == nil || len(kept) != maxNodeShellRecords-1 {
		t.Fatalf("fold kept %d changes", len(kept))
	}
	replay := *base
	for _, op := range kept {
		replay, _ = nodeShellPolicyChange(replay, op.Change)
	}
	if !reflect.DeepEqual(replay, policy) {
		t.Fatalf("folded replay %+v, want %+v", replay, policy)
	}
	if base.Revision != 1 {
		t.Fatalf("base revision %d, want 1", base.Revision)
	}
}

// A full session list lets its oldest closed sessions go; open ones stay.
func TestNodeShellRecordsDropOldestClosed(t *testing.T) {
	var records []NodeShellRecord
	for i := 0; i < maxNodeShellRecords; i++ {
		st := "closed"
		if i == 0 {
			st = "opened"
		}
		records = append(records, NodeShellRecord{Session: NodeShellSession{SessionID: fmt.Sprint(i), State: st}})
	}
	kept := dropClosedNodeShells(records)
	if len(kept) != maxNodeShellRecords-1 || kept[0].Session.SessionID != "0" || kept[1].Session.SessionID != "2" {
		t.Fatalf("kept %d, first %s %s", len(kept), kept[0].Session.SessionID, kept[1].Session.SessionID)
	}
	for i := range records {
		records[i].Session.State = "opened"
	}
	if len(dropClosedNodeShells(records)) != maxNodeShellRecords {
		t.Fatal("open sessions were dropped")
	}
}
