// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/hex"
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
	if a.Replaces != "" && len(a.Data) == 0 {
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+a.OldID+" is gone from the later export, but an import does not remove a tenant (what is under it would go too): delete it with the tenant commands after looking at what it holds")
		return w, code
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
		if a.Replaces == "" {
			w, code := state.RefuseCode(AdoptExists, "adopt tenants: the tenant "+d.ID+" already exists")
			return w, code
		}
	case "none":
		if a.Replaces != "" {
			w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+d.ID+" names an adoption it replaces, but none is recorded")
			return w, code
		}
	}
	// The ids a bundle carries are the old cluster's: they become the ids of the
	// nodes adopted for them, and an old node that was not re-registered stops
	// the tenant by name (it is never dropped).
	allowed, missing, nodesErr := p.NewNodeIDs(s, d.AllowedNodes)
	if nodesErr != nil {
		return nil, state.Invalid
	}
	if missing != "" {
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+d.ID+" names the old node "+missing+", which was not re-registered")
		return w, code
	}
	d.AllowedNodes = allowed
	for _, node := range d.AllowedNodes {
		if _, err := p.nodeOwner(s, node); err != nil {
			w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the node "+node+" is not in the cluster")
			return w, code
		}
	}
	from := access.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
	var next access.Catalog
	var err error
	if a.Replaces != "" {
		next, err = c.ReplaceAdoptedTenant(change.Principal, d, a.Replaces, from)
	} else {
		next, err = c.AdoptTenant(change.Principal, d, from)
	}
	switch {
	case errors.Is(err, access.ErrNotAdopted):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+d.ID+" does not replace the adoption recorded for it")
		return w, code
	case errors.Is(err, access.ErrOlderExport):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+d.ID+" is older than the adoption recorded for it")
		return w, code
	case errors.Is(err, access.ErrChangedHere):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt tenants: the tenant "+d.ID+" was changed in this cluster since it was adopted (servers, image sources, turned off or retiring); it is not overwritten")
		return w, code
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
	if len(a.Data) == 0 {
		return p.removeAdoptedUser(s, c, change, a)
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
		if a.Replaces == "" {
			w, code := state.RefuseCode(AdoptExists, "adopt users: an account "+d.ID+" already exists")
			return w, code
		}
	case "none":
		if a.Replaces != "" {
			w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+d.ID+" names an adoption it replaces, but none is recorded")
			return w, code
		}
	}
	if c.UsernameTaken(d.ID, d.Username) {
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the user name "+d.Username+" is used by another account (often the first administrator of this cluster: give the account that runs the import another user name, the old cluster's accounts bring their own)")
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
	from := access.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
	var next access.Catalog
	var err error
	if a.Replaces != "" {
		next, err = c.ReplaceAdoptedUser(change.Principal, d, a.Replaces, from)
	} else {
		next, err = c.AdoptUser(change.Principal, d, from)
	}
	switch {
	case errors.Is(err, access.ErrNotAdopted):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+d.ID+" does not replace the adoption recorded for it")
		return w, code
	case errors.Is(err, access.ErrOlderExport):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+d.ID+" is older than the adoption recorded for it")
		return w, code
	case errors.Is(err, access.ErrChangedHere):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+d.ID+" or one of its memberships was changed in this cluster since it was adopted")
		return w, code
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

// removeAdoptedUser takes back an adopted account the later export does not
// carry. Replaces is the digest the account was adopted from; the account that
// sends the request is never removed.
func (p Policy) removeAdoptedUser(s state.State, c access.Catalog, change Change, a exportbundle.Adoption) (map[string][]byte, state.Code) {
	if a.Replaces == "" {
		w, code := state.RefuseCode(AdoptDigestMismatch, "adopt users: the item of "+a.OldID+" has no data and replaces nothing")
		return w, code
	}
	if change.Principal == a.OldID {
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+a.OldID+" runs this import and is not removed by it")
		return w, code
	}
	next, err := c.RemoveAdoptedUser(change.Principal, a.OldID, a.Replaces)
	switch {
	case errors.Is(err, access.ErrNotAdopted):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+a.OldID+" does not replace the adoption recorded for it")
		return w, code
	case errors.Is(err, access.ErrChangedHere):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+a.OldID+" or one of its memberships was changed in this cluster since it was adopted")
		return w, code
	case errors.Is(err, access.ErrTombstonesFull):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the catalog keeps no more deleted account IDs")
		return w, code
	case errors.Is(err, access.ErrDenied):
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+a.OldID+" is the last enabled administrator or the sender may not remove it")
		return w, code
	case err != nil:
		w, code := state.RefuseCode(AdoptCheckRefused, "adopt users: the account "+a.OldID+" cannot be removed")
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
	if kind == "quotas" {
		r, err := p.Resources(s)
		if err != nil {
			return nil, err
		}
		return p.AdoptedQuotas(r), nil
	}
	if kind == "cluster-firewall" {
		return p.AdoptedClusterFirewall(s)
	}
	if kind == "virtual-apps" {
		return p.AdoptedVirtualApps(s)
	}
	if kind == "vpn-addresses" {
		return p.AdoptedVPNAddresses(s)
	}
	if kind == "egress" {
		return p.AdoptedEgress(s)
	}
	if kind == "dns-upstreams" {
		return p.AdoptedDNSUpstreams(s)
	}
	if kind == "dns-records" {
		return p.AdoptedDNSRecords(s)
	}
	if kind == "network-dns" {
		return p.AdoptedNetworkDNS(s)
	}
	switch kind {
	case "backup-stores":
		return p.AdoptedBackupStores(s)
	case "diagnostics-read":
		return p.AdoptedDiagnosticsReads(s)
	case "image-merge":
		return p.AdoptedImageMerge(s)
	case "node-shell":
		return p.AdoptedNodeShell(s)
	case "checker-policies":
		return p.AdoptedCheckerPolicies(s)
	case "image-build-policies":
		return p.AdoptedImageBuildPolicies(s)
	case "image-build-contexts":
		return p.AdoptedImageBuildContexts(s)
	case "access-settings":
		return p.AdoptedAccessSettings(s)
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
	if kind == "certs" {
		return p.AdoptedCertificates(s)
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
		off, err := p.AdoptedTenantRegistrySources(s)
		if err != nil {
			return nil, err
		}
		for id, item := range off {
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

// AdoptedCertificates lists the certificate records adopted from an export, by
// old ID (the chain's fingerprint): the digest of the export item and the
// record's own 64-bit ID.
func (p Policy) AdoptedCertificates(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.CertRecords(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range b.All() {
		if r.Adopted != nil {
			out[r.Adopted.OldID.String()] = AdoptedItem{Digest: hex.EncodeToString(r.Adopted.ExportDigest[:]), NewID: r.ID.String()}
		}
	}
	return out, nil
}
