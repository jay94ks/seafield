// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"net/netip"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// A voter holds every certificate key, whatever the record says; a key that is
// no member holds none. The placement judgment for an ingress node is
// certificateConsumerAllowed, covered by TestIngressNodeReadsCertificate...
// and, with real nodes, by the cluster fixture's gateway run.
func TestCertificateKeyHolderVotersAlwaysStrangersNever(t *testing.T) {
	f, _ := registryFixture(t)
	treeDomain(t, f, "shop.example", "")
	v := controlCertificate(t, f, 1, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 5, "admin", v.Metadata.Hosts...)}, state.Applied)
	book, err := f.p.CertRecords(f.s)
	if err != nil {
		t.Fatal(err)
	}
	record, ok := book.Record(5)
	if !ok {
		t.Fatal("no record")
	}
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	if m, _ := f.p.Members(f.s); !m.VoterKey(owner) {
		t.Fatal("the fixture node is expected to be the genesis voter")
	}
	disabled, nameless := record, record
	disabled.DisabledAt = 1
	nameless.Names = nil
	for label, r := range map[string]bool{"live": f.p.CertificateKeyHolder(f.s, owner, record, false), "disabled": f.p.CertificateKeyHolder(f.s, owner, disabled, true), "nameless": f.p.CertificateKeyHolder(f.s, owner, nameless, true)} {
		if !r {
			t.Fatalf("the voter does not hold the key of a %s record", label)
		}
	}
	if f.p.CertificateKeyHolder(f.s, [32]byte{9, 9, 9}, record, true) {
		t.Fatal("a key that is no member holds the certificate key")
	}
}

// A gateway node holds the key of a certificate for a name deep under a
// registered domain (my.stg.example), whether the record names it exactly or
// by a wildcard, or lists it second; a node outside the delegated host's
// Placement and a node with no gateway do not; with no registered domain
// above the name nobody but a voter does.
func TestCertificateKeyHolderDeepNamesUnderARegisteredDomain(t *testing.T) {
	f, bKey := gatewayDiffFixtureWithKey(t)
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("tree-domain", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.zip", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})}}, state.Applied)
	b := [32]byte(bKey.Public().(ed25519.PublicKey))
	// The gateway listens where a registered domain is secured: 443.
	setNodeGatewaysWith(t, f, "node-b", bKey, ingress.GatewayConfiguration{External: ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.10")}, Ports: []uint16{443}, Listeners: []ingress.Listener{{ID: "outside", Address: "192.0.2.10:443", TLS: true}}}})
	record := func(id certstore.CertID, names ...string) certstore.CertRecord {
		r := certstore.CertRecord{ID: id, Names: names, Source: certstore.SourceUpload, Creator: "admin", Request: fmt.Sprintf("rec-%d", id)}
		f.apply(r.Request, "create-cert-record", 0, CertRecordPut{r}, state.Applied)
		books, err := f.p.CertRecords(f.s)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := books.Record(id)
		if !ok {
			t.Fatal("no record", id)
		}
		return got
	}
	for label, c := range map[string]struct {
		rec  certstore.CertRecord
		want bool
	}{
		"exact":         {record(1, "my.stg.example.zip"), true},
		"wildcard":      {record(2, "*.stg.example.zip"), true},
		"second name":   {record(3, "other.example", "api.stg.example.zip"), true},
		"unregistered":  {record(4, "my.stg.other.example"), false},
		"only outsider": {record(5, "a.example", "b.example"), false},
	} {
		if got := f.p.CertificateKeyHolder(f.s, b, c.rec, true); got != c.want {
			t.Errorf("%s: gateway node holds the key = %v, want %v", label, got, c.want)
		}
	}
	// The delegated host is placed on another node: the gateway node is out.
	book, err = f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("tree-placement", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpPlacementSet, "stg.example.zip", tree.PlacementValue{Kind: tree.PointHost, Placement: []tree.Place{{Node: "node-a"}}})}}, state.Applied)
	for _, id := range []certstore.CertID{1, 2, 3} {
		rec, _ := mustRecord(f, id)
		if f.p.CertificateKeyHolder(f.s, b, rec, true) {
			t.Errorf("record %d: a gateway node outside the delegated host's Placement holds the key", id)
		}
	}
	// The feature off: the unrouted-domain judgments are not made.
	exact, _ := func() (certstore.CertRecord, bool) { r, _ := mustRecord(f, 1); return r, true }()
	if f.p.CertificateKeyHolder(f.s, b, exact, false) {
		t.Error("the key went to a gateway node with the feature off")
	}
	if f.p.CertificateKeyHolder(f.s, [32]byte{9, 9, 9}, exact, true) {
		t.Error("a key that is no member holds it")
	}
}

func mustRecord(f *backupCoreFixture, id certstore.CertID) (certstore.CertRecord, bool) {
	books, err := f.p.CertRecords(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	return books.Record(id)
}

// A certificate key is held by the nodes the committed state lets open it, so
// a voter may leave only when the receipts of those holders, a gateway node
// among them, show the key still has holders: the gateway node's receipt counts
// toward the floor, a record nobody but the voters opens has the voters as its
// holders, and the node leaving is never one of them.
func TestCertificateKeyReceiptsAreAskedOfTheNodesThatHoldTheKey(t *testing.T) {
	f, bKey := gatewayDiffFixtureWithKey(t)
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("tree-domain", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.zip", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})}}, state.Applied)
	setNodeGatewaysWith(t, f, "node-b", bKey, ingress.GatewayConfiguration{External: ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.10")}, Ports: []uint16{443}, Listeners: []ingress.Listener{{ID: "outside", Address: "192.0.2.10:443", TLS: true}}}})
	a, b := [32]byte(f.node.Public().(ed25519.PublicKey)), [32]byte(bKey.Public().(ed25519.PublicKey))
	f.sealReport(f.node, [32]byte{1}, f.s.Object(NodeSealsKey).Revision, state.Applied)
	f.sealReport(bKey, [32]byte{2}, f.s.Object(NodeSealsKey).Revision, state.Applied)
	put := func(id certstore.CertID, names ...string) {
		r := certstore.CertRecord{ID: id, Names: names, Source: certstore.SourceUpload, Creator: "admin", Request: fmt.Sprintf("rec-%d", id)}
		f.apply(r.Request, "create-cert-record", 0, CertRecordPut{r}, state.Applied)
	}
	put(1, "my.stg.example.zip")
	put(2, "other.example")
	members, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	needs, err := f.p.certKeyNeeds(f.s, members, "node-gone")
	if err != nil || len(needs) != 2 {
		t.Fatalf("needs %+v %v", needs, err)
	}
	holders := map[string][][32]byte{}
	for _, n := range needs {
		if n.Kind != HolderCertKey {
			t.Fatalf("kind %q", n.Kind)
		}
		holders[n.Entry.ID] = n.Candidates
	}
	has := func(id certstore.CertID, k [32]byte) bool { return slices.Contains(holders[id.String()], k) }
	if !has(1, a) || !has(1, b) {
		t.Fatalf("the voter and the gateway node hold the key of a name the gateway serves: %x", holders[certstore.CertID(1).String()])
	}
	if !has(2, a) || has(2, b) {
		t.Fatalf("a record the gateway node cannot open is held by the voters only: %x", holders[certstore.CertID(2).String()])
	}
	// The node leaving is not a holder of anything.
	if gone, err := f.p.certKeyNeeds(f.s, members, "node-b"); err != nil || slices.Contains(gone[0].Candidates, b) {
		t.Fatalf("the leaving node still holds %+v %v", gone, err)
	}

	// Receipts: the gateway node's receipt counts toward the first record's floor.
	at := int64(1000)
	receipt := func(key ed25519.PrivateKey, missing ...string) nodeseal.HolderReceipt {
		holder := [32]byte(key.Public().(ed25519.PublicKey))
		return nodeseal.SignReceipt(nodeseal.HolderReceipt{Cluster: f.p.Cluster, Target: "node-gone", Kind: HolderCertKey, Set: nodeseal.Expected(needs, holder, HolderCertKey, missing), Missing: missing, At: at}, key)
	}
	_, code := f.p.holderDecide(needs, "node-gone", false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt(f.node), receipt(bKey)}}, at)
	if code != state.Applied {
		t.Fatalf("both holders answered: %v", code)
	}
	if w, code := f.p.holderDecide(needs, "node-gone", false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt(f.node)}}, at); code == state.Applied {
		t.Fatalf("the gateway node did not answer but the removal went on: %q", joinWrites(w))
	}
	// The gateway node lacks the first key: its receipt is valid and the key is
	// under the floor.
	if _, code := f.p.holderDecide(needs, "node-gone", false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt(f.node), receipt(bKey, certstore.CertID(1).String())}}, at); code == state.Applied {
		t.Fatal("a key missing at a holder passed the floor")
	}
}
