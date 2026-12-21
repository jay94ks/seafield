// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Domains returns the registered domains of the ingress tree: one record per
// domain point, whose Data is the tree op the new cluster's ingress-tree-change
// takes (domain-add with its owner). Hosts, paths and slots under a domain
// belong to the apps that declare them and move with the apps.
func Domains(t tree.Tree) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, p := range t.Points {
		if !p.Domain {
			continue
		}
		if p.Address.Host == "" {
			return nil, fmt.Errorf("exportsource: domain point %s has no host", p.ID)
		}
		value, err := json.Marshal(tree.DomainValue{Owner: p.Owner})
		if err != nil {
			return nil, err
		}
		op, err := json.Marshal(tree.Op{Op: tree.OpDomainAdd, Address: p.Address.Host, Value: value})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: p.Address.Host, OldRevision: max(p.Since, 1), Data: op})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
