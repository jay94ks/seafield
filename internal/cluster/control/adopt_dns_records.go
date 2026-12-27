// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// AdoptDNSRecordsAction registers the records published for one domain from an
// export of an older cluster. Its payload is exportbundle.Adoption.
const AdoptDNSRecordsAction = "adopt-dns-records"

// DNSRecordsAdoption is the Data of a "dns-records" item (the release
// exporter's exportsource.DNSRecordsData): the domain's whole record list. A
// slot taken from a node's addresses names the node by its name; the importer
// maps it to the id the node has in this cluster.
type DNSRecordsAdoption struct {
	Domain  string
	Records dnsrecords.Records
}

func dnsRecordsWritten(r dnsrecords.Records) [32]byte {
	if r == nil {
		r = dnsrecords.Records{}
	}
	raw, _ := json.Marshal(r)
	return sha256.Sum256(raw)
}

func adoptDNSRecordsData(a exportbundle.Adoption) (DNSRecordsAdoption, bool) {
	var d DNSRecordsAdoption
	if len(a.Data) == 0 {
		d.Domain = a.OldID
		return d, validDNSDomain(a.OldID)
	}
	return d, strictAdoptData(a.Data, &d) && d.Domain == a.OldID && validDNSDomain(d.Domain) && len(d.Records) != 0
}

// adoptDNSRecords is the adopt-dns-records reduction on the records book. The
// item's records replace the domain's document through the ordinary record
// rules (every record is added to an empty list, slots that name a node need a
// cluster manager and an address of the node, as with dns-record-add), and the
// domain must be in the ingress tree already (adopt-domain). The provenance
// lives beside the book's documents and outlives a cleared one. The same
// content writes nothing, and an empty Data takes the adoption back by
// removing the document.
func (p Policy) adoptDNSRecords(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "dns-records")
	if code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	want, ok := adoptDNSRecordsData(a)
	if !ok {
		return refuse(AdoptDigestMismatch, "adopt dns-records: the item's data is not the records of "+a.OldID)
	}
	book, _, err := p.dnsRecordsFull(s)
	if err != nil {
		return nil, state.Invalid
	}
	trees, err := p.IngressTree(s)
	if err != nil {
		return nil, state.Invalid
	}
	point, inTree := domainPoint(trees.Tree, a.OldID)
	doc, exists := book.Docs[a.OldID]
	removal := len(a.Data) == 0
	if !removal && !inTree {
		return refuse(AdoptCheckRefused, "adopt dns-records: the domain "+a.OldID+" is not adopted yet")
	}
	if exists && doc.Left(trees.Tree) {
		return refuse(AdoptCheckRefused, "adopt dns-records: records of an earlier domain named "+a.OldID+" remain (dns-records-clear first)")
	}
	prov, has := book.Adopted[a.OldID]
	unchanged := has && dnsRecordsWritten(doc.Records) == prov.Written
	var rec *adoptedSetting
	switch {
	case has && !prov.TakenBack:
		rec = &adoptedSetting{ExportDigest: prov.ExportDigest, OldRevision: prov.OldRevision, Changed: !unchanged}
	case has && prov.TakenBack && !unchanged:
		return refuse(AdoptCheckRefused, "adopt dns-records: the records of "+a.OldID+" were changed in this cluster since they were adopted")
	case !has && exists && (a.Replaces != "" || removal):
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	freed := has && prov.TakenBack && unchanged
	verdict, w, vcode := adoptSettingCheck(a, rec, "the records of "+a.OldID)
	if verdict == settingRefused {
		return w, vcode
	}
	// Names to ids, then the records through the ordinary rules.
	members, err := p.Members(s)
	if err != nil {
		return nil, state.Invalid
	}
	ids := map[string]string{}
	for _, e := range members.Entries {
		if membership.FullMember(e) && !members.Gone(e.Peer.ID) && e.Peer.Name != "" {
			ids[string(e.Peer.Name)] = e.Peer.ID
		}
	}
	var records dnsrecords.Records
	stored := map[string]string{}
	for _, r := range doc.Records {
		for _, sl := range r.Slots {
			if sl.SourceNode != nil {
				stored[r.ID+"/"+sl.ID] = *sl.SourceNode
			}
		}
	}
	var nodes map[string][]netip.Addr
	admin := users.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "") == nil
	for _, r := range want.Records {
		r.Slots = slices.Clone(r.Slots)
		for i, sl := range r.Slots {
			if sl.SourceNode == nil {
				continue
			}
			id, known := ids[*sl.SourceNode]
			if !known {
				return refuse(AdoptCheckRefused, "adopt dns-records: the node "+*sl.SourceNode+" of "+a.OldID+" "+r.ID+"/"+sl.ID+" is not adopted yet")
			}
			sl.SourceNode = &id
			r.Slots[i] = sl
			if stored[r.ID+"/"+sl.ID] == id {
				continue
			}
			if !admin {
				return refuse(AdoptCheckRefused, "adopt dns-records: only a cluster manager picks a node ("+a.OldID+" "+r.ID+"/"+sl.ID+")")
			}
			if nodes == nil {
				if nodes, err = p.dnsNodeAddresses(s); err != nil {
					return nil, state.Invalid
				}
			}
			if list, ok := nodes[id]; !ok || len(dnsrecords.FamilyAddresses(list, dnsrecords.Family(r.Kind))) == 0 {
				return refuse(AdoptCheckRefused, "adopt dns-records: the node "+*sl.SourceNode+" of "+a.OldID+" "+r.ID+"/"+sl.ID+" has no external address of this family")
			}
		}
		if records, err = dnsrecords.Apply(records, dnsrecords.Change{Op: dnsrecords.OpRecordAdd, Record: &r}); err != nil {
			p.note("the DNS records adoption is refused: " + errText(err))
			return refuse(AdoptCheckRefused, "adopt dns-records: "+a.OldID+" does not fit this cluster (a record is not valid here)")
		}
	}
	if dnsRecordsWritten(records) == dnsRecordsWritten(doc.Records) {
		return refuse(AdoptAlready, "adopt dns-records: the domain "+a.OldID+" already has these records")
	}
	if verdict == settingNew && exists && !freed {
		return refuse(AdoptExists, "adopt dns-records: the domain "+a.OldID+" already has records set in this cluster")
	}
	if !exists && len(book.Docs) >= MaxDNSRecordDomains && len(records) != 0 {
		return refuse(AdoptCheckRefused, "adopt dns-records: too many domains with records")
	}
	next := DNSRecords{Revision: book.Revision + 1, Docs: maps.Clone(book.Docs), Adopted: maps.Clone(book.Adopted)}
	if next.Docs == nil {
		next.Docs = map[string]DomainRecords{}
	}
	if next.Adopted == nil {
		next.Adopted = map[string]PolicyAdopted{}
	}
	if len(records) == 0 {
		delete(next.Docs, a.OldID)
	} else {
		next.Docs[a.OldID] = DomainRecords{Domain: a.OldID, Revision: next.Revision, Owner: point.Owner, Generation: point.Since, Records: records}
	}
	provenance := PolicyAdopted{ExportDigest: a.Digest, OldRevision: a.OldRevision, Written: dnsRecordsWritten(records)}
	if removal {
		provenance.ExportDigest, provenance.OldRevision, provenance.TakenBack = prov.ExportDigest, prov.OldRevision, true
	}
	next.Adopted[a.OldID] = provenance
	writes, code := p.writeDNSRecords(s, next, DNSRecordsLast{Origin: op, Domain: a.OldID, From: book.Revision, To: next.Revision})
	if code != state.Applied {
		return refuse(AdoptCheckRefused, "adopt dns-records: the records of "+a.OldID+" do not fit this cluster")
	}
	return writes, code
}

// AdoptedDNSRecords lists the domains whose records were registered from an
// export, by old ID (the domain).
func (p Policy) AdoptedDNSRecords(s state.State) (map[string]AdoptedItem, error) {
	book, _, err := p.dnsRecordsFull(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for k, prov := range book.Adopted {
		if !prov.TakenBack {
			out[k] = AdoptedItem{Digest: prov.ExportDigest, NewID: k}
		}
	}
	return out, nil
}
