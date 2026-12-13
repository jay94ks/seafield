// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// An own-account row names one account: only that login hears of it.
func TestChangeWatchOwnAccountIsOwnOnly(t *testing.T) {
	ref := func(name string) control.WatchRef {
		return control.WatchRef{WatchKey: control.WatchKey{Kind: "own-account", Name: name}}
	}
	session := access.Session{User: "alice"}
	var cluster [32]byte
	if !changeWatchAllowed(access.Catalog{}, session, cluster, access.Issuer{}, 0, ref("alice")) {
		t.Fatal("own row withheld")
	}
	if changeWatchAllowed(access.Catalog{}, session, cluster, access.Issuer{}, 0, ref("bob")) || changeWatchAllowed(access.Catalog{}, session, cluster, access.Issuer{}, 0, ref("")) {
		t.Fatal("another account's row was shown")
	}
}
