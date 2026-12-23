// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// AdoptTenantAction registers a tenant from an export of an older cluster
// (next-version/adopt-command.md). Its payload is exportbundle.Adoption as is.
const AdoptTenantAction = "adopt-tenant"

// AdoptUserAction registers an account of an export, with its credentials'
// public records and memberships. The verifier records (password, token,
// recovery card, compat password) come apart with adopt-credential.
const AdoptUserAction = "adopt-user"

// Adopt refusal codes: one client-facing refusal with a sub-code, never a
// value. The leader's log names the check that failed.
const (
	AdoptUnknownKind    = "ADOPT_UNKNOWN_KIND"
	AdoptExists         = "ADOPT_EXISTS"
	AdoptDigestMismatch = "ADOPT_DIGEST_MISMATCH"
	AdoptCheckRefused   = "ADOPT_CHECK_REFUSED"
	// AdoptAlready answers an adoption of the same export digest again. It is
	// not a failure: nothing is written, and the importer (which reads
	// Adopted first) takes it as success with the existing new ID.
	AdoptAlready = "ADOPT_ALREADY"
)

// strictAdoptData decodes an item's Data (compact JSON from the exporter, in
// the exporter's field order) refusing unknown fields and trailing bytes.
func strictAdoptData(raw []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}

// adoptionOf decodes the Adoption payload and checks what every adopt action
// checks first: the kind is the action's, and the digest is the one the
// reducer recomputes from the item (the client's value is never trusted).
func adoptionOf(change Change, kind string) (exportbundle.Adoption, map[string][]byte, state.Code) {
	var a exportbundle.Adoption
	if canonical(change.Payload, &a) != nil || change.Expected != 0 {
		return a, nil, state.Invalid
	}
	w, code := checkedAdoption(a, kind)
	return a, w, code
}

// checkedAdoption is adoptionOf for an Adoption that came inside another
// payload (adopt-volume carries the node's check with it).
func checkedAdoption(a exportbundle.Adoption, kind string) (map[string][]byte, state.Code) {
	if a.Kind != kind {
		w, code := state.RefuseCode(AdoptUnknownKind, "adopt "+kind+": the item is of kind "+a.Kind)
		return w, code
	}
	if a.OldID == "" || a.Digest == "" || exportbundle.AdoptionDigest(a) != a.Digest {
		w, code := state.RefuseCode(AdoptDigestMismatch, "adopt "+kind+": the item does not match its digest")
		return w, code
	}
	return nil, state.Applied
}

// adoptTenant is the adopt-tenant reduction on catalog c. An adoption of the
// same export digest again changes nothing (ADOPT_ALREADY: a module step has to
// write, so it is a typed refusal the importer treats as success); a tenant that exists
// otherwise is refused (ADOPT_EXISTS); a node that is not in the new cluster
// refuses only this item.
func (p Policy) adoptTenant(s state.State, c access.Catalog, change Change) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(change, "tenants")
	if code != state.Applied {
		return refused, code
	}
	var d access.TenantAdoption
	if !strictAdoptData(a.Data, &d) || d.ID != a.OldID {
		w, code := state.RefuseCode(AdoptDigestMismatch, "adopt tenants: the item's data is not the tenant "+a.OldID)
		return w, code
	}
	switch c.AdoptStatusOfTenant(d.ID, a.Digest) {
	case "same":
		w, code := state.RefuseCode(AdoptAlready, "adopt tenants: the tenant "+d.ID+" is already adopted from this export")
		return w, code
	case "other":
		w, code := state.RefuseCode(AdoptExists, "adopt tenants: the tenant "+d.ID+" already exists")
		return w, code
	}
	for _, node := range d.AllowedNodes {
		if _, err := p.nodeOwner(s, node); err != nil {
			w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the node "+node+" is not in the cluster")
			return w, code
		}
	}
	next, err := c.AdoptTenant(change.Principal, d, access.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision})
	switch {
	case errors.Is(err, access.ErrDenied):
		return nil, state.Forbidden
	case errors.Is(err, access.ErrConflict):
		w, code := state.RefuseCode(AdoptExists, "adopt tenants: the tenant "+d.ID+" already exists")
		return w, code
	case err != nil:
		return nil, state.Invalid
	}
	writes, wcode := p.checkpoint(s, next)
	return writes, wcode
}

// adoptUser is the adopt-user reduction. A name another account uses, or a
// tenant the account or a credential names that is not adopted yet, refuses
// only this item and names it; the same export digest again is ADOPT_ALREADY.
func (p Policy) adoptUser(s state.State, c access.Catalog, change Change) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(change, "users")
	if code != state.Applied {
		return refused, code
	}
	var d access.UserAdoption
	if !strictAdoptData(a.Data, &d) || d.ID != a.OldID {
		w, code := state.RefuseCode(AdoptDigestMismatch, "adopt users: the item's data is not the account "+a.OldID)
		return w, code
	}
	switch c.AdoptStatusOfUser(d.ID, a.Digest) {
	case "same":
		w, code := state.RefuseCode(AdoptAlready, "adopt users: the account "+d.ID+" is already adopted from this export")
		return w, code
	case "other":
		w, code := state.RefuseCode(AdoptExists, "adopt users: an account "+d.ID+" already exists")
		return w, code
	}
	if c.UsernameTaken(d.ID, d.Username) {
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the user name "+d.Username+" is used by another account")
		return w, code
	}
	tenants := map[string]bool{}
	for _, m := range d.Memberships {
		tenants[m.Tenant] = true
	}
	for _, cr := range d.Credentials {
		for _, t := range cr.Tenants {
			tenants[t] = true
		}
	}
	for _, t := range slices.Sorted(maps.Keys(tenants)) {
		if _, ok := c.Tenant(t); !ok {
			w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the tenant "+t+" of account "+d.ID+" is not adopted yet")
			return w, code
		}
	}
	next, err := c.AdoptUser(change.Principal, d, access.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision})
	switch {
	case errors.Is(err, access.ErrDenied):
		return nil, state.Forbidden
	case errors.Is(err, access.ErrConflict):
		w, code := state.RefuseCode(AdoptExists, "adopt users: an account "+d.ID+" or its user name already exists")
		return w, code
	case errors.Is(err, access.ErrUserIDRetired):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account ID "+d.ID+" was deleted here and is not reused")
		return w, code
	case err != nil:
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+d.ID+" does not fit this cluster's account rules")
		return w, code
	}
	return p.checkpoint(s, next)
}

// AdoptedItem is what the new cluster holds of one adopted old ID: the export
// item's digest and the ID it was given (a tenant keeps its name).
type AdoptedItem struct {
	Digest string
	NewID  string
}

// Adopted lists what the catalog has adopted of kind, by old ID, so a retried
// import skips what is done. Only the kinds the reducer adopts are listed; any
// other kind is empty.
func (p Policy) Adopted(s state.State, kind string) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	if kind == "group" || kind == "secrets" {
		return p.AdoptedVault(s, kind)
	}
	if kind == "domains" {
		return p.AdoptedDomains(s)
	}
	if kind == "networks" {
		return p.AdoptedNetworks(s)
	}
	if kind == "storage" {
		return p.AdoptedStorage(s)
	}
	if kind == "volumes" {
		return p.AdoptedVolumes(s)
	}
	if kind == "nodes" {
		return p.AdoptedNodes(s)
	}
	if kind == "apps" {
		return p.AdoptedApps(s)
	}
	if kind == "registries" {
		hosted, err := p.AdoptedRegistries(s)
		if err != nil {
			return nil, err
		}
		external, err := p.AdoptedExternalRegistries(s)
		if err != nil {
			return nil, err
		}
		for id, item := range external {
			hosted[id] = item
		}
		return hosted, nil
	}
	if kind != "tenants" && kind != "users" {
		return out, nil
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	if kind == "users" {
		for _, u := range c.AdoptedUsers() {
			out[u.Adopted.OldID] = AdoptedItem{Digest: u.Adopted.ExportDigest, NewID: u.ID}
		}
		return out, nil
	}
	for _, t := range c.Tenants() {
		if t.Adopted != nil {
			out[t.Adopted.OldID] = AdoptedItem{Digest: t.Adopted.ExportDigest, NewID: t.ID}
		}
	}
	return out, nil
}
