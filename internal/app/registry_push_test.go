// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// An account's ID and login name differ; the registry's token endpoint takes
// the name.
func TestRegistryPushLogsInWithTheAccountName(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := [32]byte(public)
	catalog, err := access.New(key)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err = catalog.Enroll(key, access.User{ID: "u-1f3a", Username: "jay", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: key, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if name, ok := registryLoginName(catalog, access.Session{User: "u-1f3a"}); !ok || name != "jay" {
		t.Fatal(name, ok)
	}
	if _, ok := registryLoginName(catalog, access.Session{User: "u-gone"}); ok {
		t.Fatal("an unknown account has a login name")
	}
}
