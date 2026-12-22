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

// A port permit is a cluster manager's to see: a login with no right on the
// cluster hears nothing of it.
func TestChangeWatchPortPermitNeedsManageCluster(t *testing.T) {
	ref := control.WatchRef{WatchKey: control.WatchKey{Kind: "port-permit", Tenant: "t", Name: "node-a/8000-8100"}}
	var cluster [32]byte
	if changeWatchAllowed(access.Catalog{}, access.Session{User: "alice"}, cluster, access.Issuer{}, 0, ref) {
		t.Fatal("a login without ManageCluster was told of a port permit")
	}
}
