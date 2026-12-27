// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func TestTurningOffTheLastKeyLeavesNoLogin(t *testing.T) {
	key := func(id string) access.Credential {
		return access.Credential{ID: id, Method: access.PrivateKey, PublicKey: [32]byte{1}, Enabled: true}
	}
	for _, c := range []struct {
		name    string
		other   access.Credential
		refused bool
	}{
		{"compat password", access.Credential{ID: "other", Method: access.CompatPassword, Enabled: true}, true},
		{"compat token", access.Credential{ID: "other", Method: access.CompatToken, Enabled: true}, true},
		{"recovery card", access.Credential{ID: "other", Method: access.RecoveryCard, Enabled: true}, false},
		{"second key", key("other"), false},
		{"disabled second key", access.Credential{ID: "other", Method: access.PrivateKey}, true},
	} {
		u := access.User{ID: "person", Credentials: []access.Credential{key("only"), c.other}}
		if got := leavesNoLogin(u, "only"); got != c.refused {
			t.Fatal(c.name, got)
		}
	}
}
