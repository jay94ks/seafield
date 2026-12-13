// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// churn rewrites the ingress tree book n times; each rewrite leaves the
// parts of the old book as tombstones.
func (f *backupCoreFixture) churn(n int) {
	f.t.Helper()
	for i := 0; i < n; i++ {
		book, _ := f.p.IngressTree(f.s)
		f.apply(fmt.Sprintf("churn-%d-%d", f.s.Index(), i), IngressTreeChangeAction, book.Revision, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: fmt.Sprintf("d%d-%d.example.com", f.s.Index(), i), Value: json.RawMessage(`{"Owner":{"Kind":"cluster"}}`)}}}, state.Applied)
	}
}

func (f *backupCoreFixture) purge(want state.Code) state.Command {
	f.t.Helper()
	r := TombstonePurgeReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(f.node.Public().(ed25519.PublicKey)), RootRevision: TombstonePurgeRevision(f.s), Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, TombstonePurgeReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != want {
		f.t.Fatal("purge", res.Code, want, err)
	}
	f.s = next
	return cmd
}

// liveRows are the rows that are not tombstones, without the purge book.
func liveRows(s state.State) map[string]state.Object {
	out := map[string]state.Object{}
	for k, o := range s.Objects("") {
		if o.Present && k != TombstonePurgeKey && k != state.FeaturesUsedKey {
			out[k] = o
		}
	}
	return out
}

func TestTombstonePurgeKeepsEveryLiveRow(t *testing.T) {
	f := newBackupCore(t)
	f.churn(4)
	tombstones := PurgeablePartKeys(f.s, 1<<20)
	if len(tombstones) == 0 {
		t.Fatal("the churn left no part tombstone")
	}
	before, rows := liveRows(f.s), len(f.s.Objects(""))
	f.purge(state.Applied)
	if got := PurgeablePartKeys(f.s, 1<<20); len(got) != 0 {
		t.Fatal("tombstones left", len(got))
	}
	after := liveRows(f.s)
	if len(after) != len(before) {
		t.Fatal("live rows changed", len(before), len(after))
	}
	for k, o := range before {
		if after[k] != o {
			t.Fatal("live row differs", k)
		}
	}
	if len(f.s.Objects("")) != rows-len(tombstones)+2 { // +2: the purge book root and control/features-used
		t.Fatal("rows", rows, len(f.s.Objects("")), len(tombstones))
	}
	if book, err := f.p.IngressTree(f.s); err != nil || book.Revision == 0 {
		t.Fatal("book unreadable after the purge", err)
	}
	// Nothing left: another report has nothing to do.
	f.purge(state.NotMet)
}

// A purge removes at most a batch, in key order, the same on every node.
func TestTombstonePurgeBatchIsKeyOrdered(t *testing.T) {
	f := newBackupCore(t)
	f.churn(3)
	all := PurgeablePartKeys(f.s, 1<<20)
	first := PurgeablePartKeys(f.s, 2)
	if len(all) < 3 || len(first) != 2 || first[0] != all[0] || first[1] != all[1] {
		t.Fatal(all, first)
	}
}

func TestTombstonePurgeNeedsTheFeature(t *testing.T) {
	f := newBackupCore(t)
	f.churn(2)
	r := TombstonePurgeReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(f.node.Public().(ed25519.PublicKey)), RootRevision: 0, Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, TombstonePurgeReportBytes(r))
	cmd, _ := r.Command()
	cmd.Features = buildinfo.Features{}
	cmd.RequestID = state.ReportRequestID(cmd)
	if f.p.AdmitModule(f.s, cmd) {
		t.Fatal("a purge without the feature was admitted")
	}
	// Another node's key cannot send it for node-a.
	r.Key = [32]byte(f.admin.Public().(ed25519.PublicKey))
	r.Signature = ed25519.Sign(f.admin, TombstonePurgeReportBytes(r))
	cmd, _ = r.Command()
	if f.p.AdmitModule(f.s, cmd) {
		t.Fatal("a purge by a non-member key was admitted")
	}
}

// Only keys under a registered book root are parts; the same shape elsewhere
// is not, so a purge never touches it.
func TestPartKeyIsOnlyACheckpointBookPart(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for key, want := range map[string]bool{
		IngressTreeKey + "/" + digest + "/0":                  true,
		AppsKey + "/" + digest + "/12":                        true,
		"control/not-a-book/" + digest + "/0":                 false,
		"workload/" + digest + "/0":                           false,
		IngressTreeKey + "/" + digest + "/01":                 false,
		IngressTreeKey + "/" + digest + "/":                   false,
		IngressTreeKey + "/" + digest[:63] + "/0":             false,
		IngressTreeKey + "/" + strings.ToUpper(digest) + "/0": false,
		IngressTreeKey:                          false,
		TombstonePurgeKey + "/" + digest + "/0": false,
	} {
		if isCheckpointPartKey(key) != want {
			t.Fatalf("%q: want %v", key, want)
		}
	}
	// A tombstone of that shape under a non-book prefix survives a purge.
	f := newBackupCore(t)
	alien := "control/not-a-book/" + digest + "/0"
	for i, value := range []string{"x", ""} {
		writes := map[string][]byte{"control/not-a-book": []byte("root")}
		if value != "" {
			writes[alien] = []byte(value)
		} else {
			writes[alien] = nil
		}
		next, res, err := state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprint("alien", i), Key: "control/not-a-book", Expected: f.s.Object("control/not-a-book").Revision, Value: "x"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil || res.Code != state.Applied {
			t.Fatal(res, err)
		}
		f.s = next
	}
	if o := f.s.Object(alien); o.Present || o.Revision == 0 {
		t.Fatal("fixture: no tombstone", o)
	}
	f.churn(2)
	f.purge(state.Applied)
	if o := f.s.Object(alien); o.Present || o.Revision == 0 {
		t.Fatal("the purge removed a non-checkpoint tombstone", o)
	}
}

// Creating a part over a purged key gives the row it gives over a tombstone,
// and two replicas that apply the same commands hold the same snapshot.
func TestTombstonePurgeLeavesRecreationAndSnapshotsEqual(t *testing.T) {
	f := newBackupCore(t)
	f.churn(3)
	kept := f.s
	keys := PurgeablePartKeys(f.s, 1)
	f.purge(state.Applied)
	recreate := func(s state.State) state.Object {
		writes := map[string][]byte{IngressTreeKey: []byte("root"), keys[0]: []byte("part")}
		next, res, err := state.ApplyReduced(s, s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: s.ModuleEpoch(), RequestID: "recreate", Key: IngressTreeKey, Expected: s.Object(IngressTreeKey).Revision, Value: "x"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil || res.Code != state.Applied {
			t.Fatal(res, err)
		}
		return next.Object(keys[0])
	}
	// kept has the tombstone, f.s does not; indexes differ by the purge entry,
	// so compare the rule, not the index: both rows are present with
	// Revision == Generation == the entry's index.
	a, b := recreate(kept), recreate(f.s)
	if !a.Present || !b.Present || a.Revision != a.Generation || b.Revision != b.Generation || a.Value != b.Value {
		t.Fatal("recreated part differs", a, b)
	}
	// Replicas: the same commands give the same snapshot bytes.
	g := newBackupCore(t)
	g.churn(3)
	g.purge(state.Applied)
	x, _ := state.Encode(f.s)
	y, _ := state.Encode(g.s)
	if !bytes.Equal(x, y) {
		t.Fatal("two replicas of the same commands differ")
	}
	back, err := state.Decode(x)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := state.Encode(back); !bytes.Equal(again, x) {
		t.Fatal("a purged state does not survive a snapshot")
	}
}

// Every book that writes its rows with writeCheckpoint is a registered book
// root, so its parts are purgeable (a key missing here would only keep its
// tombstones).
func TestEveryCheckpointBookIsARegisteredRoot(t *testing.T) {
	for _, key := range []string{AppsKey, MembersKey, CatalogKey, RegistryMaintenanceKey, BackupStoresKey, CertificatesKey, ClusterBackupKey, ClusterFirewallKey, DNSRecordsKey, DNSUpstreamsKey, DiagnosticsReadKey, EgressKey, ExternalRegistriesKey, ImageMergeKey, IngressAppliedKey, IngressManagementKey, IngressTreeKey, LifecycleKey, NodeCleanupsKey, NodeShellKey, NodeStorageKey, OwnedVPSKey, ProviderAccountsKey, RegistriesKey, ResourcesKey, RootGrantsKey, TenantRegistrySourcesKey, VPSKey, VaultKey, VolumeSharesKey, VolumesKey} {
		if _, ok := bookByKey[key]; !ok {
			t.Errorf("%s writes a checkpoint but is not a registered book", key)
		}
	}
}

// The purged book set is frozen with the feature: a literal, so a build that
// registers another book cannot change what a committed purge command removes.
func TestTombstonePurgeV1RootsAreFrozen(t *testing.T) {
	want := []string{
		"control/access",
		"control/apps",
		"control/backup-stores",
		"control/certificates",
		"control/checker-lifecycle",
		"control/cluster-backups",
		"control/credentials",
		"control/diagnostics-read",
		"control/dns-records",
		"control/dns-upstreams",
		"control/egress",
		"control/external-registries",
		"control/firewall",
		"control/image-builds",
		"control/image-cache",
		"control/image-merge",
		"control/ingress-applied",
		"control/ingress-management",
		"control/ingress-tree",
		"control/members",
		"control/node-cleanups",
		"control/node-shell",
		"control/node-storage",
		"control/owned-vps",
		"control/provider-accounts",
		"control/raft-maintenance",
		"control/registries",
		"control/registry-maintenance",
		"control/resources",
		"control/root-grants",
		"control/tenant-registry-sources",
		"control/tunnel-reconnects",
		"control/vault",
		"control/volume-shares",
		"control/volumes",
		"control/vps",
	}
	got := slices.Sorted(maps.Keys(tombstonePurgeV1Roots))
	if !slices.Equal(got, want) {
		t.Fatalf("tombstonePurgeV1Roots changed; a new book needs a new feature version\n got %q\nwant %q", got, want)
	}
	// Every frozen root is a book of this build (a removed book would be a
	// compatibility change, not an edit of the list).
	for _, root := range got {
		if _, ok := bookByKey[root]; !ok {
			t.Errorf("%s is not a registered book", root)
		}
	}
}

// A registered book outside the frozen list is never purged.
func TestTombstonePurgeIgnoresBooksOutsideTheFrozenList(t *testing.T) {
	digest := strings.Repeat("a", 64)
	if !isCheckpointPartKey("control/access/" + digest + "/0") {
		t.Fatal("a frozen book's part is not recognised")
	}
	for _, root := range []string{TombstonePurgeKey, "control/later-book", "control/ingress-tree-extra"} {
		if isCheckpointPartKey(root + "/" + digest + "/0") {
			t.Errorf("%s parts would be purged", root)
		}
	}
	saved := bookByKey
	defer func() { bookByKey = saved }()
	bookByKey = maps.Clone(saved)
	bookByKey["control/later-book"] = &Book{Key: "control/later-book"}
	if isCheckpointPartKey("control/later-book/" + digest + "/0") {
		t.Error("registering a book put its parts in the frozen set")
	}
}

// The leader sends a purge only once enough part tombstones are present; the
// reducer itself still purges whatever the committed state holds.
func TestPurgeBatchWaitsForEnoughTombstones(t *testing.T) {
	f := newBackupCore(t)
	f.churn(4)
	all := PurgeablePartKeys(f.s, 1<<20)
	if len(all) == 0 {
		t.Fatal("fixture left no part tombstone")
	}
	if len(all) >= TombstonePurgeBetween {
		t.Fatal("fixture is no longer small", len(all))
	}
	if got := PurgeBatch(f.s); got != nil {
		t.Fatalf("a purge was due with %d tombstones", len(all))
	}
	if got := purgeBatchAt(f.s, len(all)+1); got != nil {
		t.Fatal("one below the threshold sent a purge")
	}
	if got := purgeBatchAt(f.s, len(all)); len(got) != len(all) {
		t.Fatalf("at the threshold got %d of %d keys", len(got), len(all))
	}
	f.purge(state.Applied) // the reducer does not look at the threshold
}
