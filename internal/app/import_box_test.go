// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// sealKeyOf is the public seal key a voter lists in the recipients document.
func sealKeyOf(t *testing.T, v *Runtime) [32]byte {
	t.Helper()
	k, err := nodeseal.NewKey(v.Identity.Private.Seed())
	if err != nil {
		t.Fatal(err)
	}
	return k.Public()
}

// boxFor seals material the way the exporter does for one voter: to that
// voter's seal key, naming the cluster and the open window in the bound ID.
// to is the key sealed to (a voter's seal key, or another key to test a box
// for nobody here); the box is listed under the voter's own identity.
func boxFor(t *testing.T, v *Runtime, epoch uint64, bundle string, it exportbundle.Item, to [32]byte, material []byte) (cluster [32]byte, boxes []exportbundle.Box) {
	t.Helper()
	cluster = v.controlPolicy.Cluster
	box, err := exportseal.Seal(to, exportbundle.AAD(it, exportbundle.BoundID(bundle, cluster, epoch), to), material)
	if err != nil {
		t.Fatal(err)
	}
	return cluster, []exportbundle.Box{{Voter: v.Identity.Public, Sealed: box}}
}
