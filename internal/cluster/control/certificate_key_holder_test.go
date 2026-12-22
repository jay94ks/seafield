// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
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
