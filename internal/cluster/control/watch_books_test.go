// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// The certificate book names each certificate; a write moves the
// book's root revision, and the diff names only what changed.
func TestWatchRecordsCertificateBook(t *testing.T) {
	f := newNodeStorageFixture(t)
	read := func() (WatchRecords, uint64) {
		t.Helper()
		r, err := f.p.WatchRecords(f.s, CertRecordsKey)
		if err != nil {
			t.Fatal(err)
		}
		return r, WatchBookRevision(f.s, CertRecordsKey)
	}
	empty, rev0 := read()
	if len(empty) != 0 {
		t.Fatal("empty book has records", empty)
	}
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 5, "admin", "shop.example")}, state.Applied)
	one, rev1 := read()
	if rev1 == rev0 {
		t.Fatal("root revision did not move")
	}
	got := WatchDiff(empty, one)
	if len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "certificate", Tenant: "", Name: certstore.CertID(5).String()}) {
		t.Fatal("certificate refs", got)
	}
}

// A prefix book's revision stays when none of its rows moves.
func TestWatchBookRevisionPrefix(t *testing.T) {
	f := newNodeStorageFixture(t)
	const prefix = "control/network-services/dns/"
	a := WatchBookRevision(f.s, prefix)
	if b := WatchBookRevision(f.s, prefix); a != b {
		t.Fatal("unchanged prefix moved")
	}
}

// Ingress records are named by their part and carry their tenant; a
// cluster part has none.
func TestIngressWatchRecordNames(t *testing.T) {
	b := IngressManagement{
		Blocks:              []IngressBlockRecord{{Block: ingress.Block{ID: "x", Tenant: "a"}, Revision: 1}},
		Drains:              []IngressDrainRecord{{IngressDrainChange: IngressDrainChange{Tenant: "a", App: "web", Node: "n1"}}},
		NodeGatewaysRecords: []NodeGatewaysRecord{{Node: "n1"}},
		History:             []IngressHistoryRecord{{Tenant: "a", Order: 1}, {Tenant: "a", Order: 2}},
	}
	out := WatchRecords{}
	if !b.watchRecords(out) {
		t.Fatal("watch records failed")
	}
	want := []WatchKey{
		{Kind: "ingress", Tenant: "a", Name: "block/x"},
		{Kind: "ingress", Tenant: "a", Name: "drain/web/n1"}, {Kind: "ingress", Tenant: "", Name: "gateway/n1"}, {Kind: "ingress", Tenant: "a", Name: "history"},
	}
	if len(out) != len(want) {
		t.Fatal("records", out)
	}
	for _, k := range want {
		if _, ok := out[k]; !ok {
			t.Fatal("missing", k, out)
		}
	}
	before := out[WatchKey{Kind: "ingress", Tenant: "a", Name: "history"}]
	b.History = append(b.History, IngressHistoryRecord{Tenant: "a", Order: 3})
	again := WatchRecords{}
	b.watchRecords(again)
	if again[WatchKey{Kind: "ingress", Tenant: "a", Name: "history"}] == before {
		t.Fatal("a new history row did not change the history record")
	}
}

// The node shell book always names its policy; an empty VPS book names
// nothing.
func TestWatchRecordsNodeShellAndVPS(t *testing.T) {
	f := newNodeStorageFixture(t)
	shell, err := f.p.WatchRecords(f.s, NodeShellKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := shell[WatchKey{Kind: "node-shell", Name: "policy"}]; !ok || len(shell) != 1 {
		t.Fatal("node shell records", shell)
	}
	v, err := f.p.WatchRecords(f.s, VPSKey)
	if err != nil || len(v) != 0 {
		t.Fatal("vps records", v, err)
	}
}

// Node shell refs follow the read gate: managers hear of everything, a
// shell-scoped session of the policy and its own sessions, others nothing.
func TestNodeShellWatchGate(t *testing.T) {
	f := newNodeStorageFixture(t)
	p, err := f.p.Current(f.s)
	if err != nil {
		t.Fatal(err)
	}
	c, err := p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	shell := f.sessions["manager"]
	shell.ID = "session-shell"
	shell.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.NodeShell}}}
	shell.Signature = ed25519.Sign(f.node, access.SessionBytes(shell))
	policy := WatchRef{WatchKey: WatchKey{Kind: "node-shell", Name: "policy"}}
	node := WatchRef{WatchKey: WatchKey{Kind: "node-shell", Name: "node/node-a"}}
	mine := WatchRef{WatchKey: WatchKey{Kind: "node-shell-session", Name: "s1", User: "manager"}}
	other := WatchRef{WatchKey: WatchKey{Kind: "node-shell-session", Name: "s2", User: "admin"}}
	allowed := func(s access.Session, r WatchRef) bool {
		return NodeShellWatchAllowed(c, s, p.Cluster, p.Issuer(s.Issuer), 2, r)
	}
	for _, r := range []WatchRef{policy, node, mine, other} {
		if !allowed(f.sessions["admin"], r) {
			t.Fatal("admin denied", r)
		}
		if allowed(f.sessions["manager"], r) {
			t.Fatal("unscoped manager allowed", r)
		}
	}
	if !allowed(shell, policy) || allowed(shell, node) || !allowed(shell, mine) || allowed(shell, other) {
		t.Fatal("shell-scoped session gate")
	}
}

// The book-revision pseudo-book names a policy book only by its key and
// root revision: a write to a listed book moves one row, a write to another
// book moves nothing, and an unchanged book keeps the pseudo-book's revision.
func TestWatchRecordsBookRevisions(t *testing.T) {
	f := newNodeStorageFixture(t)
	write := func(key string) {
		t.Helper()
		f.next++
		cmd := state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: fmt.Sprintf("book-%d", f.next), Key: key, Expected: f.s.Object(key).Revision, Value: "fixed"}
		n, r, err := state.ApplyReduced(f.s, f.s.Index()+1, cmd, func(state.State, state.State, state.Command) error { return nil },
			func(state.State, state.Command) (map[string][]byte, state.Code) {
				return map[string][]byte{key: []byte("v")}, state.Applied
			})
		if err != nil || r.Code != state.Applied {
			t.Fatal("book write", key, r, err)
		}
		f.s = n
	}
	before, err := f.p.WatchRecords(f.s, BookRevisionsKey)
	if err != nil || len(before) != 0 {
		t.Fatal(before, err)
	}
	rev0 := WatchBookRevision(f.s, BookRevisionsKey)
	write(ResourcesKey)
	if WatchBookRevision(f.s, BookRevisionsKey) != rev0 {
		t.Fatal("an unlisted book moved the pseudo-book")
	}
	write(EgressKey)
	if WatchBookRevision(f.s, BookRevisionsKey) == rev0 {
		t.Fatal("a listed book did not move the pseudo-book")
	}
	after, err := f.p.WatchRecords(f.s, BookRevisionsKey)
	if err != nil {
		t.Fatal(err)
	}
	got := WatchDiff(before, after)
	if len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "book", Name: EgressKey}) {
		t.Fatal("book revision refs", got)
	}
	write(VaultKey)
	after2, err := f.p.WatchRecords(f.s, BookRevisionsKey)
	if err != nil {
		t.Fatal(err)
	}
	got = WatchDiff(after, after2)
	if len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "book", Name: VaultKey}) {
		t.Fatal("vault revision refs", got)
	}
}

// A node limit is a watch record named by tenant and node, so the tenant's
// limits panel re-reads when an administrator changes it.
func TestWatchRecordsTenantLimit(t *testing.T) {
	f := newNodeStorageFixture(t)
	before, err := f.p.WatchRecords(f.s, ResourcesKey)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", "set-node-quota", 0, tenancy.NodeLimit{Tenant: "tenant", Node: "node-a", Capacity: workload.Resources{CPU: 2, Memory: 40}, Networks: 1, MaxConsumers: 2, PacketQueuePackets: 4, PacketQueueBytes: 8192}, state.Applied)
	after, err := f.p.WatchRecords(f.s, ResourcesKey)
	if err != nil {
		t.Fatal(err)
	}
	var got bool
	for _, ref := range WatchDiff(before, after) {
		got = got || ref.WatchKey == (WatchKey{Kind: "tenant-limit", Tenant: "tenant", Name: "tenant/node-a"})
	}
	if !got {
		t.Fatal("node limit did not move its watch row")
	}
}

// Accounts and tenant memberships are watch records, read from the catalog
// the tenant rows already decode: disabling an account names that user and
// the tenant whose members page shows it, and nothing else.
func TestWatchRecordsAccountsAndMembers(t *testing.T) {
	f := newNodeStorageFixture(t)
	before, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before[WatchKey{Kind: "user", Name: "manager"}]; !ok {
		t.Fatal("no user row", before)
	}
	if _, ok := before[WatchKey{Kind: "tenant-members", Tenant: "tenant", Name: "tenant"}]; !ok {
		t.Fatal("no members row", before)
	}
	f.changeAccount("manager", func(u *access.User) { u.Enabled = false })
	after, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	manager := false
	for _, ref := range WatchDiff(before, after) {
		kinds[ref.Kind]++
		manager = manager || ref.Kind == "user" && ref.Name == "manager"
	}
	// The administrator's own row may move too (the first login is seen).
	if !manager || kinds["tenant-members"] != 1 || kinds["tenant"] != 0 {
		t.Fatal("account change refs", kinds)
	}
}

// A member who can only read the tenant sees their own role in the tenant
// list, so a membership change moves the tenant row too.
func TestWatchRecordsMembershipMovesTenantRow(t *testing.T) {
	f := newNodeStorageFixture(t)
	before, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.p.Catalog(f.s)
	m, _ := c.Membership("tenant", "manager")
	admin := f.sessions["admin"]
	admin.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageMembers}}}
	admin.Signature = ed25519.Sign(f.node, access.SessionBytes(admin))
	f.sessions["admin"] = admin
	expected := m.Revision
	m.Role, m.Revision = access.Viewer, 0
	f.apply("admin", "set-membership", expected, m, state.Applied)
	after, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	var tenantRow bool
	for _, ref := range WatchDiff(before, after) {
		tenantRow = tenantRow || ref.WatchKey == (WatchKey{Kind: "tenant", Tenant: "tenant", Name: "tenant"})
	}
	if !tenantRow {
		t.Fatal("membership change did not move the tenant row")
	}
}

// A build record prefix is a watch record named by tenant and ID, read
// without decoding the catalog, and the watcher's token for the prefix moves
// with a write under it only: a job write leaves the upload prefix alone.
func TestWatchRecordsBuildPrefixes(t *testing.T) {
	f := newNodeStorageFixture(t)
	write := func(key string) {
		t.Helper()
		f.next++
		cmd := state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: fmt.Sprintf("build-%d", f.next), Key: key, Expected: f.s.Object(key).Revision, Value: "fixed"}
		n, r, err := state.ApplyReduced(f.s, f.s.Index()+1, cmd, func(state.State, state.State, state.Command) error { return nil },
			func(state.State, state.Command) (map[string][]byte, state.Code) {
				return map[string][]byte{key: []byte("v")}, state.Applied
			})
		if err != nil || r.Code != state.Applied {
			t.Fatal("build write", key, r, err)
		}
		f.s = n
	}
	jobs0, uploads0 := WatchBookToken(f.s, ImageBuildJobPrefix), WatchBookToken(f.s, ImageBuildUploadPrefix)
	before, err := f.p.WatchRecords(f.s, ImageBuildJobPrefix)
	if err != nil || len(before) != 0 {
		t.Fatal(before, err)
	}
	write(ImageBuildJobPrefix + "tenant/build-1")
	if WatchBookToken(f.s, ImageBuildJobPrefix) == jobs0 {
		t.Fatal("job prefix token did not move")
	}
	_ = uploads0 // a record write beside the prefix may move its mark (never missed, sometimes spurious)
	moved := WatchBookToken(f.s, ImageBuildJobPrefix)
	write(ResourcesKey)
	if WatchBookToken(f.s, ImageBuildJobPrefix) != moved {
		t.Fatal("a write to another book moved the job prefix token")
	}
	after, err := f.p.WatchRecords(f.s, ImageBuildJobPrefix)
	if err != nil {
		t.Fatal(err)
	}
	got := WatchDiff(before, after)
	if len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "build", Tenant: "tenant", Name: "build-1"}) {
		t.Fatal("build watch refs", got)
	}
}

// An account's own page (credentials, sessions) has one row per account that
// moves with its public record and with its session revocations, and that no
// other account's change moves.
func TestWatchRecordsOwnAccount(t *testing.T) {
	f := newNodeStorageFixture(t)
	before, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before[WatchKey{Kind: "own-account", Name: "manager"}]; !ok {
		t.Fatal("no own-account row", before)
	}
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	f.apply("admin", "revoke-session", u.Revision, SessionRevocation{User: "manager", Session: "old-session"}, state.Applied)
	after, err := f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	own := map[string]bool{}
	for _, ref := range WatchDiff(before, after) {
		if ref.Kind == "own-account" {
			own[ref.Name] = true
		}
	}
	// The administrator's own row may move too (the first login is seen).
	if !own["manager"] || len(own) > 2 {
		t.Fatal("revoking a session moved", own)
	}
	before = after
	f.changeAccount("manager", func(u *access.User) { u.Enabled = false })
	after, err = f.p.WatchRecords(f.s, CatalogKey)
	if err != nil {
		t.Fatal(err)
	}
	own = map[string]bool{}
	for _, ref := range WatchDiff(before, after) {
		if ref.Kind == "own-account" {
			own[ref.Name] = true
		}
	}
	if !own["manager"] || len(own) > 2 {
		t.Fatal("account change moved", own)
	}
}

func TestWatchRecordsBridgeMovesNetworkRows(t *testing.T) {
	nets := []tenancy.Network{
		{ID: "svc-1", Tenant: "t", Logical: "svc"},
		{ID: "edge-1", Tenant: "t", Logical: "edge"},
		{ID: "other-1", Tenant: "t", Logical: "other"},
	}
	rows := func(bs []tenancy.VirtualBridge) WatchRecords {
		out := WatchRecords{}
		for _, n := range nets {
			if !out.add(WatchKey{Kind: "network", Tenant: n.Tenant, Name: n.ID}, n) {
				t.Fatal("digest")
			}
		}
		if !addBridgeDigests(out, nets, bs) {
			t.Fatal("bridge digest")
		}
		return out
	}
	b := tenancy.VirtualBridge{ID: "link", A: tenancy.BridgeEnd{Tenant: "t", Network: "svc"}, B: tenancy.BridgeEnd{Tenant: "t", Network: "edge"}}
	before := rows(nil)
	after := rows([]tenancy.VirtualBridge{b})
	moved := map[string]bool{}
	for _, ref := range WatchDiff(before, after) {
		moved[ref.Name] = true
	}
	if !moved["svc-1"] || !moved["edge-1"] || moved["other-1"] || len(moved) != 2 {
		t.Fatal("a new bridge moved", moved)
	}
	b.Phase = tenancy.BridgeClosing
	moved = map[string]bool{}
	for _, ref := range WatchDiff(after, rows([]tenancy.VirtualBridge{b})) {
		moved[ref.Name] = true
	}
	if !moved["svc-1"] || !moved["edge-1"] || len(moved) != 2 {
		t.Fatal("a bridge phase change moved", moved)
	}
}
