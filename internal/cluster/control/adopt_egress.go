// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// AdoptEgressAction registers one egress record (the cluster's, a workspace's
// or a cluster app's) from an export of an older cluster. Its payload is
// exportbundle.Adoption.
const AdoptEgressAction = "adopt-egress"

// PolicyAdoption is the Data of an "egress" or "dns-upstreams" item: one
// record's whole lists (the release exporter's exportsource.PolicyData). Scope
// is the record: "cluster", "tenant/<t>" or, for egress, "clusterapp/<name>".
// FailureKeep is the cluster record's of dns-upstreams only.
type PolicyAdoption struct {
	Scope       string
	Allow       []string `json:",omitempty"`
	Deny        []string `json:",omitempty"`
	FailureKeep string   `json:",omitempty"`
}

// PolicyAdopted is what a book of level records remembers of the export item
// that made a record. It stays when the record goes empty (a record with no
// entries is no record), so a taken-back adoption is still known.
type PolicyAdopted struct {
	ExportDigest string
	OldRevision  uint64
	// Written is the SHA-256 of the lists the adoption stored; a record whose
	// lists hash otherwise was changed here since.
	Written [32]byte
	// TakenBack: a later import took the adoption back (the record is empty).
	// It is no longer listed, and the next item is a first adoption.
	TakenBack bool `json:",omitempty"`
}

// policyWritten hashes a record's lists, not its revision (which every change
// of the book moves).
func policyWritten(allow, deny []string, failureKeep string) [32]byte {
	raw, _ := json.Marshal(PolicyAdoption{Allow: nonNil(allow), Deny: nonNil(deny), FailureKeep: failureKeep})
	return sha256.Sum256(raw)
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// listDelta is the change that turns have into want: what is only in want is
// added, what is only in have is removed.
func listDelta(have, want []string) *netpolicy.ListDelta {
	d := &netpolicy.ListDelta{}
	for _, e := range want {
		if !slices.Contains(have, e) {
			d.Add = append(d.Add, e)
		}
	}
	for _, e := range have {
		if !slices.Contains(want, e) {
			d.Remove = append(d.Remove, e)
		}
	}
	if len(d.Add)+len(d.Remove) == 0 {
		return nil
	}
	return d
}

// adoptEgressScope reads the record an egress adoption names from its old ID.
func adoptEgressScope(a exportbundle.Adoption) (netpolicy.Scope, PolicyAdoption, bool) {
	scope, ok := egressRecordScope(a.OldID)
	var d PolicyAdoption
	if !ok {
		return scope, d, false
	}
	if len(a.Data) != 0 {
		if !strictAdoptData(a.Data, &d) || d.Scope != a.OldID || d.FailureKeep != "" || len(d.Allow)+len(d.Deny) == 0 {
			return scope, d, false
		}
	}
	return scope, d, true
}

// adoptEgress is the adopt-egress reduction on the egress book. The item
// replaces the record's lists through CheckEgressChange, the same grammar,
// address classes and cluster-level denies as the ordinary change. The record's
// first adoption takes only a record nobody set here (or one the adoption made
// and a later import took back, unless it was changed since); the same content
// again writes nothing; another digest replaces the recorded one only under
// adoptSettingCheck, and an empty Data takes the adoption back by emptying the
// record.
func (p Policy) adoptEgress(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "egress")
	if code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	scope, want, ok := adoptEgressScope(a)
	if !ok || egressClusterApp(scope) && !clusterAppName(scope.App) {
		return refuse(AdoptDigestMismatch, "adopt egress: the item's data is not the egress record "+a.OldID)
	}
	if scope.Tenant != "" {
		if t, ok := users.Tenant(scope.Tenant); !ok || t.Phase != access.TenantActive {
			return refuse(AdoptCheckRefused, "adopt egress: the tenant of "+a.OldID+" is not adopted yet")
		}
	}
	disk, err := p.egress(s)
	if err != nil {
		return nil, state.Invalid
	}
	book, _ := p.Egress(s)
	record := egressRecord(scope)
	layers := book.recordLayers(scope)
	current := layers[len(layers)-1].Record
	exists := len(current.Allow)+len(current.Deny) != 0
	prov, has := disk.Adopted[record]
	unchanged := has && policyWritten(current.Allow, current.Deny, "") == prov.Written
	removal := len(a.Data) == 0
	var rec *adoptedSetting
	switch {
	case has && !prov.TakenBack:
		rec = &adoptedSetting{ExportDigest: prov.ExportDigest, OldRevision: prov.OldRevision, Changed: !unchanged}
	case has && prov.TakenBack && !unchanged:
		return refuse(AdoptCheckRefused, "adopt egress: the record "+a.OldID+" was changed in this cluster since it was adopted")
	case !has && exists && (a.Replaces != "" || removal):
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	freed := has && prov.TakenBack && unchanged
	verdict, w, vcode := adoptSettingCheck(a, rec, "the egress record "+a.OldID)
	if verdict == settingRefused {
		return w, vcode
	}
	if slices.Equal(nonNil(current.Allow), nonNil(want.Allow)) && slices.Equal(nonNil(current.Deny), nonNil(want.Deny)) {
		return refuse(AdoptAlready, "adopt egress: the record "+a.OldID+" already has this content")
	}
	if verdict == settingNew && exists && !freed {
		return refuse(AdoptExists, "adopt egress: the record "+a.OldID+" is already set in this cluster")
	}
	change := EgressChange{Scope: scope, Change: netpolicy.Change{Allow: listDelta(current.Allow, want.Allow), Deny: listDelta(current.Deny, want.Deny)}}
	next, err := p.CheckEgressChange(s, book, current.Revision, change)
	if err != nil {
		p.note("the egress adoption is refused: " + errText(err))
		return refuse(AdoptCheckRefused, "adopt egress: "+a.OldID+" does not fit this cluster (an entry is not valid here, or denied above)")
	}
	records := maps.Clone(disk.Records)
	if records == nil {
		records = map[string]netpolicy.LevelRecord{}
	}
	if len(next.Allow)+len(next.Deny) == 0 {
		delete(records, record)
	} else {
		records[record] = next
	}
	provenance := PolicyAdopted{ExportDigest: a.Digest, OldRevision: a.OldRevision, Written: policyWritten(next.Allow, next.Deny, "")}
	if removal {
		provenance.ExportDigest, provenance.OldRevision, provenance.TakenBack = prov.ExportDigest, prov.OldRevision, true
	}
	adopted := maps.Clone(disk.Adopted)
	if adopted == nil {
		adopted = map[string]PolicyAdopted{}
	}
	adopted[record] = provenance
	disk.Records, disk.Adopted, disk.Revision = records, adopted, disk.Revision+1
	disk.Last = &EgressLast{Origin: op, Record: record, From: current.Revision, To: disk.Revision}
	return p.writeEgress(s, disk)
}

// AdoptedEgress lists the egress records registered from an export, by old ID
// (the record's scope).
func (p Policy) AdoptedEgress(s state.State) (map[string]AdoptedItem, error) {
	disk, err := p.egress(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for k, prov := range disk.Adopted {
		if !prov.TakenBack {
			out[k] = AdoptedItem{Digest: prov.ExportDigest, NewID: k}
		}
	}
	return out, nil
}

// egressLastChange is the change the last origin made, for its event and its
// verifier: an ordinary change as it was sent, and an adopt command as the
// delta its item stands for (a takeback reads as removing everything).
func egressLastChange(last *EgressLast) (EgressChange, bool) {
	var c EgressChange
	if last.Origin.Change.Action != AdoptEgressAction {
		return c, canonical(last.Origin.Change.Payload, &c) == nil
	}
	var a exportbundle.Adoption
	if canonical(last.Origin.Change.Payload, &a) != nil {
		return c, false
	}
	scope, d, ok := adoptEgressScope(a)
	if !ok {
		return c, false
	}
	c.Scope = scope
	c.Change = netpolicy.Change{Allow: listDelta(nil, d.Allow), Deny: listDelta(nil, d.Deny)}
	return c, true
}

// egressAdoptOrigin is the verifier's rule for an adopt origin: it is valid
// only beside the provenance its payload makes (a takeback exactly when the
// item has no Data), and it carries no revision of its own.
func egressAdoptOrigin(last *EgressLast, adopted map[string]PolicyAdopted) bool {
	return policyAdoptOrigin(last.Origin, last.Record, adopted)
}

// policyAdoptOrigin is that rule for a book of level records: op is the adopt
// command that wrote record, adopted the book's provenance.
func policyAdoptOrigin(op UserOperation, record string, adopted map[string]PolicyAdopted) bool {
	var a exportbundle.Adoption
	prov, has := adopted[record]
	return has && op.Change.Expected == 0 && canonical(op.Change.Payload, &a) == nil && exportbundle.AdoptionDigest(a) == a.Digest &&
		prov.TakenBack == (len(a.Data) == 0) && (prov.TakenBack || prov.ExportDigest == a.Digest)
}
