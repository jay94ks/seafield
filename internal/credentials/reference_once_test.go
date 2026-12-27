// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
)

// A cluster import treats a stored verifier reference as the same verifier: it
// skips a credential whose reference is stored. That is safe only if a
// reference holds one value for good, and a new password, token or card always
// gets a reference of its own. This holds for every method that has a verifier.
func TestAVerifierReferenceHoldsOneValueAndEveryNewSecretGetsANewReference(t *testing.T) {
	now := time.Now().Unix()
	initial := func(op byte, m access.Method) InitialRequest {
		r := InitialRequest{Schema: 1, Cluster: [32]byte{41}, Owner: [32]byte{42}, Operation: [32]byte{op}, User: "u1", Username: "u.one", Credential: "c1", Profile: BuiltinProfile, Method: m, ExpectedUserRevision: 1, At: now}
		if m == access.Token {
			r.Seconds = 3600
		}
		return r
	}
	compat := func(op byte) CompatRequest {
		return CompatRequest{Schema: 1, Cluster: [32]byte{41}, Owner: [32]byte{42}, Operation: [32]byte{op}, User: "u1", Username: "u.one", Credential: "c1", ExpectedUserRevision: 1, At: now, Purposes: []string{"registry"}}
	}
	cases := []struct {
		name         string
		method       access.Method
		first, again string // the reference of a first and of a replacing secret for the same credential
	}{
		{"password", access.Password, initial(1, access.Password).Reference(), initial(2, access.Password).Reference()},
		{"token", access.Token, initial(1, access.Token).Reference(), initial(2, access.Token).Reference()},
		{"compat password", access.CompatPassword, compat(1).Reference(), compat(2).Reference()},
		{"recovery card", access.RecoveryCard, RecoveryCardReference("u1", "card-000000000001"), RecoveryCardReference("u1", "card-000000000002")},
	}
	for _, c := range cases {
		if c.first == c.again {
			t.Fatalf("%s: a replacing secret got the same reference %s", c.name, c.first)
		}
		ledger := &fakeLedger{ready: true, records: map[string]BuiltinRecord{}}
		store := NewBuiltinStore(ledger)
		ref, err := Reference(c.first)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		method := c.method
		if method == access.CompatPassword {
			method = access.Password // the record of a compat password is a password record
		}
		bind := Binding{Reference: c.first, User: "u1", Credential: "c1", Method: method, At: now}
		if err := store.Put(context.Background(), ref, strings.Repeat("1", 64), []byte("first value"), bind); err != nil {
			t.Fatalf("%s: first write: %v", c.name, err)
		}
		if err := store.Put(context.Background(), ref, strings.Repeat("2", 64), []byte("second value"), bind); err == nil {
			t.Fatalf("%s: a second value was written at the same reference", c.name)
		}
		got, err := store.Fetch(context.Background(), ref)
		if err != nil || string(got) != "first value" {
			t.Fatalf("%s: the stored value is %q (%v), want the first", c.name, got, err)
		}
	}
}
