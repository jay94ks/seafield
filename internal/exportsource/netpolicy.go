// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// PolicyData is the Data of an "egress" or "dns-upstreams" item: one record's
// whole lists, which the new cluster's adopt applies as the delta that adds
// every entry to the empty record (the same change the set command takes, with
// the record revision 0). Scope is the record: "cluster", "tenant/<t>" or, for
// egress, "clusterapp/<name>". FailureKeep is the cluster record's of
// dns-upstreams only.
type PolicyData struct {
	Scope       string
	Allow       []string `json:",omitempty"`
	Deny        []string `json:",omitempty"`
	FailureKeep string   `json:",omitempty"`
}

// PolicyRecord is one record of a level book, named by its scope.
type PolicyRecord struct {
	Scope string
	Rec   netpolicy.LevelRecord
}

// PolicyRecords converts the records of an egress or DNS upstream book. A
// record that never held an entry is not an item. failureKeep is the cluster
// record's retention text (dns-upstreams), empty for egress; a cluster record
// that has only that setting is still an item.
func PolicyRecords(all []PolicyRecord, failureKeep string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, r := range all {
		d := PolicyData{Scope: r.Scope, Allow: append([]string(nil), r.Rec.Allow...), Deny: append([]string(nil), r.Rec.Deny...)}
		if r.Scope == "cluster" {
			d.FailureKeep = failureKeep
		}
		if len(d.Allow) == 0 && len(d.Deny) == 0 && d.FailureKeep == "" {
			continue
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: r.Scope, OldRevision: max(r.Rec.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
