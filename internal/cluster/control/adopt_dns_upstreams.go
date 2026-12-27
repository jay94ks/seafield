// SPDX-License-Identifier: Apache-2.0

package control

import (
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// AdoptDNSUpstreamsAction registers one upstream DNS record (the cluster's or a
// workspace's) from an export of an older cluster. Its payload is
// exportbundle.Adoption; its Data is PolicyAdoption (FailureKeep belongs to the
// cluster record).
const AdoptDNSUpstreamsAction = "adopt-dns-upstreams"

// adoptDNSUpstreamsPayload reads the record an adoption names: the tenant ("" for
// the cluster) and the item's data.
func adoptDNSUpstreamsPayload(payload []byte) (tenant string, d PolicyAdoption, ok bool) {
	var a exportbundle.Adoption
	if canonical(payload, &a) != nil {
		return "", d, false
	}
	return adoptDNSUpstreamsScope(a)
}

func adoptDNSUpstreamsScope(a exportbundle.Adoption) (tenant string, d PolicyAdoption, ok bool) {
	switch {
	case a.OldID == "cluster":
	case strings.HasPrefix(a.OldID, "tenant/") && validID(strings.TrimPrefix(a.OldID, "tenant/")):
		tenant = strings.TrimPrefix(a.OldID, "tenant/")
	default:
		return "", d, false
	}
	if len(a.Data) != 0 {
		if !strictAdoptData(a.Data, &d) || d.Scope != a.OldID || tenant != "" && d.FailureKeep != "" || len(d.Allow)+len(d.Deny) == 0 && d.FailureKeep == "" {
			return "", d, false
		}
		if d.FailureKeep != "" && !validFailureKeep(d.FailureKeep) {
			return "", d, false
		}
	}
	return tenant, d, true
}

// dnsUpstreamsLastChange is the change the last origin made, for its event: an
// ordinary change as it was sent, and an adopt command as the delta its item
// stands for.
func dnsUpstreamsLastChange(last DNSUpstreamsLast) DNSUpstreamsChange {
	var c DNSUpstreamsChange
	if last.Origin.Change.Action != AdoptDNSUpstreamsAction {
		_ = canonical(last.Origin.Change.Payload, &c)
		return c
	}
	tenant, d, ok := adoptDNSUpstreamsPayload(last.Origin.Change.Payload)
	if !ok {
		return c
	}
	c.Tenant, c.FailureKeep = tenant, d.FailureKeep
	c.Change = netpolicy.Change{Allow: listDelta(nil, d.Allow), Deny: listDelta(nil, d.Deny)}
	return c
}

// dnsListDelta turns the have list into want. The allow list is ordered, so
// the whole order follows the removes and adds when it differs.
func dnsListDelta(have, want []string, ordered bool) *netpolicy.ListDelta {
	d := listDelta(have, want)
	if !ordered {
		return d
	}
	kept := slices.DeleteFunc(slices.Clone(have), func(e string) bool { return !slices.Contains(want, e) })
	after := append(kept, want[:0:0]...)
	for _, e := range want {
		if !slices.Contains(have, e) {
			after = append(after, e)
		}
	}
	if slices.Equal(after, want) {
		return d
	}
	if d == nil {
		d = &netpolicy.ListDelta{}
	}
	d.Order = slices.Clone(want)
	return d
}

// adoptDNSUpstreams is the adopt-dns-upstreams reduction on the DNS upstreams
// book, built like adoptEgress: the record's lists (and the cluster record's
// failure keep) replace through DNSUpstreams.Apply, the provenance lives beside
// the record in the checkpoint, the same content writes nothing, and an empty
// Data takes the adoption back by returning the record to its default (the
// cluster record's default is the server's own resolver).
func (p Policy) adoptDNSUpstreams(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "dns-upstreams")
	if code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	tenant, want, ok := adoptDNSUpstreamsScope(a)
	if !ok {
		return refuse(AdoptDigestMismatch, "adopt dns-upstreams: the item's data is not the DNS upstreams record "+a.OldID)
	}
	if tenant != "" {
		if t, ok := users.Tenant(tenant); !ok || t.Phase != access.TenantActive {
			return refuse(AdoptCheckRefused, "adopt dns-upstreams: the tenant of "+a.OldID+" is not adopted yet")
		}
	}
	d, _, err := p.dnsUpstreams(s)
	if err != nil {
		return nil, state.Invalid
	}
	record := dnsUpstreamsRecord(tenant)
	removal := len(a.Data) == 0
	current, keep, defaults := d.tenant(tenant), "", PolicyAdoption{}
	if tenant == "" {
		current, keep = d.Global, d.FailureKeep
		defaults = PolicyAdoption{Allow: netpolicy.DefaultDNSCluster().Allow, FailureKeep: DefaultDNSFailureKeep}
		if !removal && want.FailureKeep == "" {
			want.FailureKeep = DefaultDNSFailureKeep
		}
		if removal {
			want = defaults
		}
	}
	// A record counts as set when it differs from what an untouched cluster has.
	exists := len(current.Allow)+len(current.Deny) != 0 && !(tenant == "" && current.Revision == 0) || tenant == "" && keep != DefaultDNSFailureKeep
	prov, has := d.Adopted[record]
	unchanged := has && policyWritten(current.Allow, current.Deny, keep) == prov.Written
	var rec *adoptedSetting
	switch {
	case has && !prov.TakenBack:
		rec = &adoptedSetting{ExportDigest: prov.ExportDigest, OldRevision: prov.OldRevision, Changed: !unchanged}
	case has && prov.TakenBack && !unchanged:
		return refuse(AdoptCheckRefused, "adopt dns-upstreams: the record "+a.OldID+" was changed in this cluster since it was adopted")
	case !has && exists && (a.Replaces != "" || removal):
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	freed := has && prov.TakenBack && unchanged
	verdict, w, vcode := adoptSettingCheck(a, rec, "the DNS upstreams record "+a.OldID)
	if verdict == settingRefused {
		return w, vcode
	}
	if slices.Equal(nonNil(current.Allow), nonNil(want.Allow)) && slices.Equal(nonNil(current.Deny), nonNil(want.Deny)) && (tenant != "" || keep == want.FailureKeep) {
		return refuse(AdoptAlready, "adopt dns-upstreams: the record "+a.OldID+" already has this content")
	}
	if verdict == settingNew && exists && !freed {
		return refuse(AdoptExists, "adopt dns-upstreams: the record "+a.OldID+" is already set in this cluster")
	}
	change := DNSUpstreamsChange{Tenant: tenant, Change: netpolicy.Change{Allow: dnsListDelta(current.Allow, want.Allow, true), Deny: dnsListDelta(current.Deny, want.Deny, false)}}
	if tenant == "" && keep != want.FailureKeep {
		change.FailureKeep = want.FailureKeep
	}
	next, err := d.Apply(change, current.Revision)
	if err != nil {
		p.note("the DNS upstreams adoption is refused: " + errText(err))
		return refuse(AdoptCheckRefused, "adopt dns-upstreams: "+a.OldID+" does not fit this cluster (an entry is not valid here, or denied above)")
	}
	written := next.tenant(tenant)
	nextKeep := ""
	if tenant == "" {
		written, nextKeep = next.Global, next.FailureKeep
	}
	provenance := PolicyAdopted{ExportDigest: a.Digest, OldRevision: a.OldRevision, Written: policyWritten(written.Allow, written.Deny, nextKeep)}
	if removal {
		provenance.ExportDigest, provenance.OldRevision, provenance.TakenBack = prov.ExportDigest, prov.OldRevision, true
	}
	next.Adopted = maps.Clone(d.Adopted)
	if next.Adopted == nil {
		next.Adopted = map[string]PolicyAdopted{}
	}
	next.Adopted[record] = provenance
	return p.writeDNSUpstreams(s, next, DNSUpstreamsLast{Origin: &op, Tenant: tenant, From: d.Revision, To: next.Revision})
}

// AdoptedDNSUpstreams lists the DNS upstreams records registered from an
// export, by old ID (the record's scope).
func (p Policy) AdoptedDNSUpstreams(s state.State) (map[string]AdoptedItem, error) {
	d, _, err := p.dnsUpstreams(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for k, prov := range d.Adopted {
		if !prov.TakenBack {
			out[k] = AdoptedItem{Digest: prov.ExportDigest, NewID: k}
		}
	}
	return out, nil
}
