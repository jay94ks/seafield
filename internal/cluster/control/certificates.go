// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// CertificateQuery reads the store list in ID order, or one certificate with
// its public chain when ID is set. After is "<revision>:<last ID>".
type CertificateQuery struct {
	ID    string `json:",omitempty"`
	After string `json:",omitempty"`
}

func (q CertificateQuery) Valid() bool {
	if q.ID != "" {
		_, fp := certstore.ParseID(q.ID)
		_, rec := certstore.ParseCertID(q.ID)
		return (fp || rec) && q.After == ""
	}
	return len(q.After) <= 128
}

const certificatePageSize = 32

type CertificatePage struct {
	Next         string `json:",omitempty"`
	Revision     uint64
	Certificates []certstore.PublicEntry `json:",omitempty"`
	// Chain is the public chain PEM of the one certificate an ID query read.
	Chain []byte `json:",omitempty"`
	// ACMEResponder is the HTTP-01 responder setting, on the first page only.
	ACMEResponder *certstore.ACMEResponder `json:",omitempty"`
	// ResponderRevision is the revision set-acme-responder expects, on the
	// first page only.
	ResponderRevision uint64 `json:",omitempty"`
}

// ACMEResponderChange is the payload of set-acme-responder: a canonical
// IP:port (certstore.NormalizeResponder), or empty to clear it.
type ACMEResponderChange struct{ Address string }

func (p Policy) CertificateAllowed(s state.State, session access.Session, at int64, action string) error {
	p, err := p.Current(s)
	if err != nil {
		return err
	}
	users, err := p.Catalog(s)
	if err != nil {
		return err
	}
	if users.OperationAllowed(session, action) != nil || users.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil {
		return access.ErrDenied
	}
	return nil
}

// treeDomains are the registered domain names: the ingress tree's domain
// points.
// TreeDomains are the registered domain names.
func (p Policy) TreeDomains(s state.State) ([]string, error) { return p.treeDomains(s) }

func (p Policy) treeDomains(s state.State) ([]string, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, pt := range book.Tree.Points {
		if pt.Domain {
			names = append(names, pt.Address.Host)
		}
	}
	slices.Sort(names)
	return names, nil
}

// CertificateBodies gives the body this node holds of a record, if any. A
// node that holds none of them lists the records alone.
type CertificateBodies = func(certstore.CertRecord) (certstore.CertBody, bool)

// CertificateRows are the rows of every record, links computed from the
// bodies body gives.
func (p Policy) CertificateRows(s state.State, at int64, body CertificateBodies) (certstore.RecordBook, []certstore.PublicEntry, error) {
	book, err := p.CertRecords(s)
	if err != nil {
		return book, nil, err
	}
	domains, err := p.treeDomains(s)
	if err != nil {
		return book, nil, err
	}
	if body == nil {
		body = func(certstore.CertRecord) (certstore.CertBody, bool) { return certstore.CertBody{}, false }
	}
	return book, certstore.Rows(book, body, domains, at), nil
}

func (p Policy) CertificatePage(s state.State, session access.Session, at int64, q CertificateQuery, body CertificateBodies) (CertificatePage, error) {
	if !q.Valid() || p.CertificateAllowed(s, session, at, "certificates") != nil {
		return CertificatePage{}, access.ErrDenied
	}
	book, rows, err := p.CertificateRows(s, at, body)
	if err != nil {
		return CertificatePage{}, err
	}
	out := CertificatePage{Revision: book.Revision}
	if q.ID != "" {
		// A record id, or a leaf fingerprint: the current one, or the one an
		// adopted certificate had in the old cluster.
		var rec certstore.CertID
		if id, ok := certstore.ParseCertID(q.ID); ok {
			rec = id
		} else if fp, ok := certstore.ParseID(q.ID); ok {
			if r, ok := book.ByOldID(fp); ok {
				rec = r.ID
			}
			for _, row := range rows {
				if row.Metadata.ID == fp && row.State != certstore.StateNoBody {
					rec = row.Record
				}
			}
		}
		// A missing ID is an empty page, not a refusal.
		for _, row := range rows {
			if row.Record == rec && rec != 0 {
				out.Certificates = []certstore.PublicEntry{row}
				if r, ok := book.Record(rec); ok && body != nil {
					if b, ok := body(r); ok {
						out.Chain = b.Certificate.Chain
					}
				}
			}
		}
		return out, nil
	}
	after := ""
	if q.After != "" {
		revision, tail, ok := strings.Cut(q.After, ":")
		n, e := strconv.ParseUint(revision, 10, 64)
		if !ok || e != nil || n != book.Revision || strconv.FormatUint(n, 10) != revision {
			return out, access.ErrConflict
		}
		if _, ok := certstore.ParseCertID(tail); !ok {
			return out, access.ErrInvalid
		}
		after = tail
	} else if rb, err := p.ACMEResponder(s); err == nil {
		out.ACMEResponder, out.ResponderRevision = rb.Responder, rb.Revision
	}
	for _, row := range rows {
		if row.Record.String() <= after {
			continue
		}
		if len(out.Certificates) == certificatePageSize {
			out.Next = strconv.FormatUint(book.Revision, 10) + ":" + out.Certificates[len(out.Certificates)-1].Record.String()
			break
		}
		out.Certificates = append(out.Certificates, row)
	}
	return out, nil
}
func (p Policy) authorizeCertificate(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
}

// CertificateMaterialRead asks a holder for the key of one stored
// certificate (ID, pinned by its digest) for a host the consumer serves.
// The consumer serves it either as an ingress node of the committed tree
// (no Source, no Registry) or as the owner of a registry run whose
// authority is that host (Registry). Source is no longer used and must be
// zero (R2).
type CertificateMaterialRead struct {
	Schema                         uint8
	Cluster, Consumer, Certificate [32]byte
	ID                             certstore.ID
	// Record is the live certificate asked for (0 for the old catalog).
	Record   certstore.CertID `json:",omitempty"`
	Host     string
	Source   deployment.ObjectRef
	Registry *RegistryCertificateSource `json:",omitempty"`
	At       int64
}

// RegistryCertificateSource names one active registry run.
type RegistryCertificateSource struct {
	Tenant, ID string
	Generation uint64
}

// RegistryHost is the host a registry authority is served under (an IP in
// canonical form).
func RegistryHost(authority string) string {
	u, err := url.Parse("https://" + authority)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().String()
	}
	return host
}

// CertificateRecordAccess is the check a consumer passes before it may have the key of a live certificate: the record
// q.Record must exist, be enabled and name the host, and the consumer must
// serve it. It returns the record; the caller finds the body held for it.
func (p Policy) CertificateRecordAccess(s state.State, caller [32]byte, q CertificateMaterialRead, at int64, domainCert bool) (certstore.CertRecord, error) {
	if q.Schema != 2 || q.Cluster != p.Cluster || q.Record == 0 || !p.ownsResource(s, caller, q.Consumer) || q.At > at || at-q.At > 60 {
		return certstore.CertRecord{}, access.ErrDenied
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(caller) {
		return certstore.CertRecord{}, access.ErrDenied
	}
	book, err := p.CertRecords(s)
	if err != nil {
		return certstore.CertRecord{}, err
	}
	rec, ok := book.Record(q.Record)
	if !ok || rec.Disabled() || !rec.Covers(q.Host) {
		return certstore.CertRecord{}, access.ErrDenied
	}
	if err := p.certificateConsumerAllowed(s, q, rec.Covers, domainCert); err != nil {
		return certstore.CertRecord{}, err
	}
	return rec, nil
}

// certificateConsumerAllowed checks that the node asking for a certificate's
// key serves the host it names: the active registry run it belongs to, or an
// ingress node whose committed placement opens TLS for host (or for a host the
// certificate covers). covers says which hosts the certificate answers.
func (p Policy) certificateConsumerAllowed(s state.State, q CertificateMaterialRead, covers func(string) bool, domainCert bool) error {
	if q.Registry != nil {
		book, err := p.Registries(s)
		if err != nil {
			return err
		}
		entry, ok := book.Entry(q.Registry.Tenant, q.Registry.ID)
		if q.Source != (deployment.ObjectRef{}) || !ok || entry.Deleted || entry.Active == nil || entry.Active.Generation != q.Registry.Generation || entry.Active.Owner != q.Consumer || RegistryHost(entry.Active.Spec.Authority) != q.Host {
			return access.ErrDenied
		}
		return nil
	}
	if q.Source != (deployment.ObjectRef{}) {
		return access.ErrDenied
	}
	// An ingress node reads the key only for a host it opens TLS for
	// (tree.View.CertificateHolder, the same Placement judgment the
	// runtime answers by): the committed tree answers host on a Secured
	// port, and the Placement there names this node, or with no Placement
	// one of its enabled gateways in its committed NodeGateways record
	// listens on that port. A node.yaml-only gateway gets no key unless
	// the Placement names its node.
	members, err := p.Members(s)
	if err != nil {
		return err
	}
	node := ""
	for _, e := range members.Entries {
		if p.resourceNodeOwner(s, e.Peer.ID, q.Consumer, true) {
			node = e.Peer.ID
			break
		}
	}
	if node == "" {
		return access.ErrDenied
	}
	management, err := p.IngressManagement(s)
	if err != nil {
		return err
	}
	gateways := map[string][]uint16{}
	if r, ok := management.NodeGateways(node); ok {
		for kind, g := range map[string]ingress.Gateway{"external": r.Configuration.External, "local": r.Configuration.Local} {
			if g.Enabled {
				gateways[kind] = g.Ports
			}
		}
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return err
	}
	// The key belongs to the certificate, not to one SNI host: a node that
	// serves any host the certificate covers may hold it (a wildcard used by
	// hosts on different nodes, or by a registry host on its own port,
	// answers the handshake of every host it covers).
	view := tree.Build(book.Tree)
	if !view.CertificateHolder(q.Host, node, gateways) && !view.CertificateHolderFor(covers, node, gateways) &&
		!(domainCert && (view.CertificateHolderDomain(q.Host, node, gateways) || view.CertificateHolderForDomains(covers, node, gateways))) {
		return access.ErrDenied
	}
	return nil
}

// CertificateKeyHolder reports whether node holds the data key of rec's
// certificates (per-node sealing, devel next-version/per-node-sealing.md): every
// voter, an ingress node whose committed placement opens TLS for a host the
// record covers, and the node that runs a hosted registry for such a host (the
// same judgments that let a node read the key today). A record
// that names no host has voters only. The answer is a function of the committed
// state, so asking costs no Raft write.
func (p Policy) CertificateKeyHolder(s state.State, node [32]byte, rec certstore.CertRecord, domainCert bool) bool {
	members, err := p.Members(s)
	if err != nil {
		return false
	}
	if members.VoterKey(node) {
		return true
	}
	if rec.Disabled() || len(rec.Names) == 0 || !members.WorkKey(node) {
		return false
	}
	// A node that runs a hosted registry holds the key of the certificate for
	// the registry's authority host.
	if book, err := p.Registries(s); err == nil {
		for _, e := range book.Entries() {
			if !e.Deleted && e.Active != nil && e.Active.Owner == node && rec.Covers(RegistryHost(e.Active.Spec.Authority)) {
				return true
			}
		}
	}
	// Any name of the record may qualify: a record of several names, or a
	// wildcard (judged by the name it hangs under), is held by a node that
	// serves one of them.
	for _, name := range rec.Names {
		q := CertificateMaterialRead{Schema: 2, Cluster: p.Cluster, Consumer: node, Record: rec.ID, Host: strings.TrimPrefix(name, "*.")}
		if p.certificateConsumerAllowed(s, q, rec.Covers, domainCert) == nil {
			return true
		}
	}
	return false
}
