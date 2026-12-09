// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// The same server under a rotated key keeps its default root: a default
// registration under the new key does not replace it (only a server that took
// a removed one's name does).
func TestRotatedServerKeepsItsDefaultStorageRoot(t *testing.T) {
	f := newBackupCore(t)
	routeReportControlConfiguration(t, f)
	register := func(private ed25519.PrivateKey, want state.Code) {
		t.Helper()
		key := [32]byte(private.Public().(ed25519.PublicKey))
		d := nodestorage.DefaultDefinition("node-a", key, "/var/lib/sfc-storage")
		r := NodeStorageReport{Schema: 1, Cluster: f.p.Cluster, Reporter: key, Action: "default", Default: &d, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(NodeStorageKey).Revision, Index: f.s.Index()}
		r.Signature = ed25519.Sign(private, NodeStorageReportBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		n, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != want {
			t.Fatal("default report", result.Code, want, err)
		}
		f.s = n
	}
	register(f.node, state.Applied)
	roots, _ := f.p.NodeStorage(f.s)
	before, _ := roots.Root("node-a", nodestorage.DefaultRootID)
	next := rotateCheckerProbeOwner(t, f, "node-a", f.node, 77)
	register(next, state.NotMet)
	roots, _ = f.p.NodeStorage(f.s)
	after, ok := roots.Root("node-a", nodestorage.DefaultRootID)
	if !ok || after.Generation != before.Generation || after.Definition.Key != before.Definition.Key {
		t.Fatal("the rotated server lost its default root", after)
	}
}
