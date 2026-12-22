// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
)

// Adopted is where a re-registered network came from: the export item's
// digest, its old ID (tenant/name) and its old revision. It is the network's
// provenance, the same record every adopted kind keeps.
type Adopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
}

func (a Adopted) valid() bool {
	if len(a.ExportDigest) != 64 || a.OldID == "" || len(a.OldID) > 256 {
		return false
	}
	for _, c := range a.ExportDigest {
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

// AdoptedNetwork is one adopted logical network.
type AdoptedNetwork struct {
	Tenant, Name string
	Adopted      Adopted
}

// AdoptStatus says whether the logical network tenant/name was adopted from
// the export item with digest: "same", "other" (a network of that name exists,
// adopted from something else or not adopted at all) or "none".
func (n Networks) AdoptStatus(tenant, name, digest string) string {
	found := false
	for _, v := range n.networks {
		if v.System || v.Tenant != tenant || v.ID != name && v.Logical != name {
			continue
		}
		found = true
		if v.Adopted != nil && v.Adopted.ExportDigest == digest {
			return "same"
		}
	}
	if found {
		return "other"
	}
	return "none"
}

// AdoptedNetworks lists the logical networks adopted from an export, by
// tenant and name.
func (n Networks) AdoptedNetworks() []AdoptedNetwork {
	seen := map[string]bool{}
	var out []AdoptedNetwork
	for _, v := range n.networks {
		if v.Adopted == nil || v.System || seen[key(v.Tenant, v.Logical)] {
			continue
		}
		seen[key(v.Tenant, v.Logical)] = true
		out = append(out, AdoptedNetwork{Tenant: v.Tenant, Name: v.Logical, Adopted: *v.Adopted})
	}
	slices.SortFunc(out, func(a, b AdoptedNetwork) int {
		if c := strings.Compare(a.Tenant, b.Tenant); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// AdoptTUN registers a TUN network from an export: CreateTUN's rules (pools,
// quotas, the new cluster's tunnel addresses and owner keys) with the
// provenance written on every member. It never takes over a network of the
// same name (ErrConflict), and a refusal changes nothing.
func (n Networks) AdoptTUN(c access.Catalog, quotas Quotas, actor string, d TUNDefinition, a Adopted) (Networks, error) {
	if !a.valid() {
		return n, ErrPolicy
	}
	next, err := n.CreateTUN(c, quotas, actor, n.revision, d)
	if err != nil {
		return n, err
	}
	for k, v := range next.networks {
		if v.Tenant == d.Tenant && v.Logical == d.Name && v.Adopted == nil {
			v.Adopted = &Adopted{ExportDigest: a.ExportDigest, OldID: a.OldID, OldRevision: a.OldRevision}
			next.networks[k] = v
		}
	}
	return next, nil
}
