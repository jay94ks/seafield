// SPDX-License-Identifier: Apache-2.0

package access

import "testing"

// The last private key of an account cannot be turned off when only
// credentials that never log in would be left.
func TestLastPrivateKeyStaysWhileNothingElseLogsIn(t *testing.T) {
	login := func(id string, seed byte) Credential {
		return Credential{ID: id, Method: PrivateKey, PublicKey: [32]byte{seed, 2}, Enabled: true}
	}
	for _, c := range []struct {
		name  string
		other Credential
		ok    bool
	}{
		{"compat password", Credential{ID: "other", Method: CompatPassword, VerifierRef: "private-backend-reference", Enabled: true, Purposes: []string{"registry"}, Cluster: true}, false},
		{"compat token", compatToken("other", []string{"registry"}, "tenant"), false},
		{"recovery card", card("other", "K7Q29MXA"), true},
		{"second key", login("other", 9), true},
	} {
		u := User{ID: "person", Username: "person", Enabled: true, Credentials: []Credential{login("only", 1), c.other}}
		if !validUser(u) {
			t.Fatal(c.name, "account is not valid")
		}
		if _, err := u.WithPrivateKeyDisabled("only"); (err == nil) != c.ok {
			t.Fatal(c.name, err)
		}
	}
}
