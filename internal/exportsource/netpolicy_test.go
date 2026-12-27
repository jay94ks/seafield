// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/netpolicy"
)

func TestPolicyRecordsCarryTheListsAndSkipEmptyRecords(t *testing.T) {
	recs, err := PolicyRecords([]PolicyRecord{
		{Scope: "tenant/shop", Rec: netpolicy.LevelRecord{Revision: 4, Allow: []string{"example.com"}, Deny: []string{"10.0.0.0/8"}}},
		{Scope: "cluster", Rec: netpolicy.LevelRecord{Revision: 2, Deny: []string{"169.254.0.0/16"}}},
		{Scope: "tenant/idle", Rec: netpolicy.LevelRecord{Revision: 9}},
	}, "")
	if err != nil || len(recs) != 2 || recs[0].OldID != "cluster" || recs[1].OldID != "tenant/shop" || recs[1].OldRevision != 4 {
		t.Fatalf("recs %+v err %v", recs, err)
	}
	var d PolicyData
	if json.Unmarshal(recs[1].Data, &d) != nil || d.Scope != "tenant/shop" || len(d.Allow) != 1 || len(d.Deny) != 1 || d.FailureKeep != "" {
		t.Fatalf("data %s", recs[1].Data)
	}
}

// The cluster record of the DNS book carries the failure retention even when
// its lists are empty, and only the cluster record does.
func TestPolicyRecordsCarryTheFailureKeepOnTheClusterRecordOnly(t *testing.T) {
	recs, err := PolicyRecords([]PolicyRecord{
		{Scope: "cluster", Rec: netpolicy.LevelRecord{Revision: 1}},
		{Scope: "tenant/shop", Rec: netpolicy.LevelRecord{Revision: 3, Allow: []string{"1.1.1.1"}}},
	}, "3d")
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs %+v err %v", recs, err)
	}
	var c, s PolicyData
	json.Unmarshal(recs[0].Data, &c)
	json.Unmarshal(recs[1].Data, &s)
	if c.FailureKeep != "3d" || s.FailureKeep != "" {
		t.Fatalf("cluster %+v tenant %+v", c, s)
	}
}
