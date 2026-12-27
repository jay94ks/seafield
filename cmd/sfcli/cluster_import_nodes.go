// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// checkNodeReferences finds, before any cluster is asked, every server an item
// of the bundle names that the bundle's own nodes do not carry. Tenants,
// networks and hosted registries name a server by the id the old cluster knew
// it by; quotas, storage and volumes name it by name. The new cluster turns
// both into the id of the server adopted for it, so a reference nothing
// answers to would stop the import at that item: here each one is named at
// once, by kind, item and server. A server removed from the old cluster long
// ago and still named by a tenant is shown the same way and is cleaned there
// with the ordinary command; nothing is dropped silently.
func checkNodeReferences(b exportbundle.Bundle) error {
	names := map[string]bool{}
	oldIDs := map[string]bool{}
	for _, it := range b.Items {
		if it.Kind != "nodes" {
			continue
		}
		names[it.OldID] = true
		var d control.NodeAdoptionData
		if json.Unmarshal(it.Data, &d) == nil && d.OldNodeID != "" {
			oldIDs[d.OldNodeID] = true
		}
	}
	var problems []string
	byID := func(it exportbundle.Item, id string) {
		if id != "" && !oldIDs[id] {
			problems = append(problems, fmt.Sprintf("%s/%s names the old node %s, which the bundle's nodes do not carry (a node removed from the old cluster is cleaned out there with the ordinary command; nothing is dropped here)", it.Kind, it.OldID, id))
		}
	}
	byName := func(it exportbundle.Item, name string) {
		if name != "" && !names[name] {
			problems = append(problems, fmt.Sprintf("%s/%s names the node %s, which the bundle's nodes do not carry", it.Kind, it.OldID, name))
		}
	}
	for _, it := range b.Items {
		switch it.Kind {
		case "tenants":
			var d access.TenantAdoption
			if json.Unmarshal(it.Data, &d) == nil {
				for _, id := range d.AllowedNodes {
					byID(it, id)
				}
			}
		case "networks":
			var d control.NetworkAdoption
			if json.Unmarshal(it.Data, &d) == nil {
				for _, m := range d.Members {
					byID(it, m.Node)
				}
			}
		case "registries":
			var d control.RegistryAdoptionData
			if json.Unmarshal(it.Data, &d) == nil && d.Type == "hosted" {
				byID(it, d.Spec.Node)
			}
		case "quotas":
			var d control.QuotaAdoption
			if json.Unmarshal(it.Data, &d) == nil {
				byName(it, d.Node)
			}
		case "storage":
			var d control.StorageAdoption
			if json.Unmarshal(it.Data, &d) == nil {
				byName(it, d.Node)
			}
		case "volumes":
			var d control.VolumeAdoptionData
			if json.Unmarshal(it.Data, &d) == nil {
				byName(it, d.Node)
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	errs := make([]error, len(problems))
	for i, p := range problems {
		errs[i] = errors.New(p)
	}
	return fmt.Errorf("%w: %d reference(s) to a server the export does not carry:\n%w", exportbundle.ErrImport, len(problems), errors.Join(errs...))
}
