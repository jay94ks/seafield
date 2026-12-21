// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/secrets"
)

// GroupData is the Data of a "group" item: a group of the secret tree, adopted
// before the secrets under it.
type GroupData struct {
	Realm, ID, Parent string
	Kind              string
	ACL               secrets.ACL
	// Order is the IDs of the group's children in their current order: the
	// order decides which value wins when keys overlap.
	Order []string
}

// SecretData is the Data of a "secrets" item. The value is never here: a
// built-in secret's value travels only in the sealed box; an external one
// moves by Reference alone.
type SecretData struct {
	Realm, ID, Parent string
	Kind              string
	Keys              []string
	ACL               secrets.ACL
	// Reference is set for a secret held in an external provider (never for a
	// built-in one): the new cluster must already have that profile.
	Reference *secrets.Reference `json:",omitempty"`
}

// VaultRecords converts the secret trees (realm "" is the cluster tree) into
// group and secret records. The realm's root group is exported too (Parent "",
// Depth 0): the new cluster creates the realm's tree from it. The
// system-managed apps group (with what is under it: app inputs return when the
// apps are redeployed) is not exported, and retired objects are tombstones. An object that is not
// Active, or that is protected by a password, refuses the export: it is in
// flight or cannot be carried yet, and silence would break the one-to-one
// check.
func VaultRecords(trees map[string]secrets.Tree) (groups, secretRecs []exportbundle.Record, err error) {
	realms := make([]string, 0, len(trees))
	for r := range trees {
		realms = append(realms, r)
	}
	sort.Strings(realms)
	for _, realm := range realms {
		t := trees[realm]
		byID := map[string]secrets.Object{}
		for _, o := range t.Objects() {
			byID[o.ID] = o
		}
		// underApps: the object is the apps group or sits under it.
		underApps := func(o secrets.Object) bool {
			for hops := 0; hops <= len(byID); hops++ {
				if o.ID == secrets.AppsGroup {
					return true
				}
				p, ok := byID[o.Parent]
				if !ok {
					return false
				}
				o = p
			}
			return false
		}
		for _, o := range t.Objects() {
			if o.Status == secrets.Retired || underApps(o) {
				continue
			}
			where := fmt.Sprintf("secret object %s/%s", realm, o.ID)
			if o.Status != secrets.Active {
				return nil, nil, fmt.Errorf("exportsource: %s is %s: let the change finish before the export", where, o.Status)
			}
			if o.Protected || o.VerifierRef != "" || o.VerifierBinding != nil {
				return nil, nil, fmt.Errorf("exportsource: %s is protected by a password; that cannot be exported yet", where)
			}
			id := realm + "/" + o.ID
			switch o.Kind {
			case secrets.Group:
				raw, err := json.Marshal(GroupData{Realm: realm, ID: o.ID, Parent: o.Parent, Kind: "group", ACL: o.ACL, Order: kept(o.Entries, byID)})
				if err != nil {
					return nil, nil, err
				}
				groups = append(groups, exportbundle.Record{OldID: id, OldRevision: max(o.Revision, 1), Data: raw, Depth: depth(o, byID)})
			case secrets.Secret:
				d := SecretData{Realm: realm, ID: o.ID, Parent: o.Parent, Kind: "secret", Keys: slices.Clone(o.Reference.Keys), ACL: o.ACL}
				sort.Strings(d.Keys)
				builtin := o.Reference.Profile == secrets.BuiltinProfile
				if builtin && o.Reference.Revision == 0 {
					return nil, nil, fmt.Errorf("exportsource: %s has no value yet", where)
				}
				if !builtin {
					ref := o.Reference
					ref.Keys = slices.Clone(ref.Keys)
					d.Reference = &ref
				}
				raw, err := json.Marshal(d)
				if err != nil {
					return nil, nil, err
				}
				secretRecs = append(secretRecs, exportbundle.Record{OldID: id, OldRevision: max(o.Reference.Revision, 1), Data: raw, HasSecret: builtin, Depth: depth(o, byID)})
			default:
				return nil, nil, fmt.Errorf("exportsource: %s has an unknown kind", where)
			}
		}
	}
	return groups, secretRecs, nil
}

// depth is the length of the parent chain: a child of the root has depth 1.
func depth(o secrets.Object, byID map[string]secrets.Object) uint32 {
	var n uint32
	for o.Parent != "" && n <= exportbundle.MaxDepth {
		p, ok := byID[o.Parent]
		if !ok {
			break
		}
		o = p
		n++
	}
	return n
}

// kept lists the children that are exported: retired ones are not in Entries,
// and a child under the apps group never is.
func kept(entries []string, byID map[string]secrets.Object) []string {
	out := []string{}
	for _, id := range entries {
		if o, ok := byID[id]; ok && o.Status != secrets.Retired && id != secrets.AppsGroup {
			out = append(out, id)
		}
	}
	return out
}
