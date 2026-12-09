// SPDX-License-Identifier: Apache-2.0

package access

import "testing"

func TestExplainSessionSaysNothingWithoutIssuerSignature(t *testing.T) {
	var c Catalog
	if kind, _ := c.ExplainSession(Session{Schema: 1}, [32]byte{1}, Issuer{Enabled: true, Key: [32]byte{2}, Epoch: 1}, 100); kind != SessionInvalid {
		t.Fatal(kind)
	}
}

func TestExplainSessionNamesTheCheck(t *testing.T) {
	c := enrolled(t)
	for want, mutate := range map[string]func(*Session){
		SessionExpired:        func(s *Session) { s.ExpiresAt = 100 },
		SessionInFuture:       func(s *Session) { s.IssuedAt = 100 + ClockSkewDefaultSeconds + 5 },
		SessionAccountChanged: func(s *Session) { s.AccountRevision++ },
		SessionInvalid:        func(s *Session) { s.ExpiresAt = 100 + MaxSessionSeconds + 1 },
	} {
		bad, issuer, _ := signedSession(c, "admin", "key", []Scope{{Tenant: "*", Actions: []Action{Read}}})
		mutate(&bad)
		bad = resign(bad)
		if c.VerifySession(bad, key(1), issuer, 100) == nil {
			t.Fatal("accepted", want)
		}
		kind, skew := c.ExplainSession(bad, key(1), issuer, 100)
		if kind != want || want == SessionInFuture && skew != ClockSkewDefaultSeconds+5 {
			t.Fatalf("%s: got %s skew %d", want, kind, skew)
		}
	}
	// Not signed by the issuer: nothing more than invalid.
	s, issuer, _ := signedSession(c, "admin", "key", []Scope{{Tenant: "*", Actions: []Action{Read}}})
	s.ExpiresAt = 100
	if kind, _ := c.ExplainSession(s, key(1), issuer, 100); kind != SessionInvalid {
		t.Fatal(kind)
	}
}
