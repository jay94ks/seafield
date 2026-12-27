// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/tls"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

func stampedVersion(n byte, notAfter int64) ingress.CertificateVersion {
	return ingress.CertificateVersion{Digest: [32]byte{n}, Fingerprint: [32]byte{n}, NotAfter: notAfter, Certificate: tls.Certificate{PrivateKey: struct{}{}}}
}

// A recheck of a host whose load saw the same committed index and no
// validity boundary is answered by the stamp: any committed change (a renewal,
// a revoke, a removed domain, a lost permit, a removed member) moves the index
// and loads in full; the clock matters only at a boundary; a cache that no
// longer holds what the load returned is not the stamped answer.
func TestCertStampAnswersOnlyAnUnchangedLoad(t *testing.T) {
	var s certStamps
	one, two := stampedVersion(1, 5000), stampedVersion(2, 9000)
	previous := []ingress.CertificateVersion{one, two}
	if s.fresh("a.test", 7, 100, previous) {
		t.Fatal("a host never loaded was fresh")
	}
	s.record("a.test", 7, 6000, previous)
	if !s.fresh("a.test", 7, 100, previous) || !s.fresh("a.test", 7, 4999, previous) {
		t.Fatal("an unchanged load was not fresh")
	}
	for name, ok := range map[string]bool{
		"a newer committed index (renewal, revoke, domain, permit, member)": s.fresh("a.test", 8, 100, previous),
		"an older index (another view)":                                     s.fresh("a.test", 6, 100, previous),
		"a validity boundary passed":                                        s.fresh("a.test", 7, 6000, previous),
		"a certificate expired":                                             s.fresh("a.test", 7, 5000, previous),
		"another host":                                                      s.fresh("b.test", 7, 100, previous),
		"a cache with another certificate":                                  s.fresh("a.test", 7, 100, []ingress.CertificateVersion{one, stampedVersion(3, 9000)}),
		"a cache with fewer certificates":                                   s.fresh("a.test", 7, 100, previous[:1]),
		"an empty cache":                                                    s.fresh("a.test", 7, 100, nil),
	} {
		if ok {
			t.Errorf("%s still answered by the stamp", name)
		}
	}
	// A cache entry without its key is not an answer either.
	bare := stampedVersion(1, 5000)
	bare.Certificate.PrivateKey = nil
	if s.fresh("a.test", 7, 100, []ingress.CertificateVersion{bare, two}) {
		t.Fatal("a pair without a key was fresh")
	}
	s.forget("a.test")
	if s.fresh("a.test", 7, 100, previous) {
		t.Fatal("a forgotten host was fresh")
	}
}

func TestCertStampsStayBounded(t *testing.T) {
	var s certStamps
	for i := 0; i < certStampLimit+50; i++ {
		s.record(string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676))+".test", 1, 100, []ingress.CertificateVersion{stampedVersion(1, 100)})
	}
	if len(s.m) > certStampLimit {
		t.Fatalf("%d stamps", len(s.m))
	}
}
