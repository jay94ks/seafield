// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/vps"
)

func controlVPSCredential(t *testing.T, f *nodeStorageFixture, account string, sealer ed25519.PrivateKey) *vps.SealedCredential {
	t.Helper()
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), account)
	s, err := sealRemembered(f.p.Cluster, account, fmt.Sprintf("user-%d", f.next+1), vps.Credential{AccessKey: "AK-0001", SecretKey: "SECRET"}, key, sealer)
	if err != nil {
		t.Fatal(err)
	}
	return &s
}

// vpsAccount connects provider account name with its VPS feature and, like
// the old put-vps-account did, writes the VPS book once (empty settings),
// so a test's VPS revisions stay as they were.
func (f *nodeStorageFixture) vpsAccount(name, vendor string, cred *vps.SealedCredential) {
	f.t.Helper()
	features := []string{ProviderVPSManaged}
	if vendor == "hostinger" {
		features = []string{ProviderVPSOwned}
	}
	c, _ := f.p.ProviderAccounts(f.s)
	f.apply("admin", PutProviderAccountAction, c.Revision, ProviderAccountPut{Name: name, Vendor: vendor, Features: features, Credential: cred}, state.Applied)
	v, _ := f.p.VPS(f.s)
	f.apply("admin", SetVPSAccountAction, v.Revision, VPSAccountSet{Name: name}, state.Applied)
}

func (f *nodeStorageFixture) removeProviderAccount(name string, want state.Code) {
	f.t.Helper()
	c, _ := f.p.ProviderAccounts(f.s)
	f.apply("admin", RemoveProviderAccountAction, c.Revision, ProviderAccountSelection{Name: name}, want)
}

func TestVPSAccountSettings(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", SetVPSAccountAction, 0, VPSAccountSet{Name: "main", OverageKRWPerGB: 50}, state.NotMet) // no account
	f.vpsAccount("main", "iwinv", controlVPSCredential(t, f, "main", f.node))
	f.apply("manager", SetVPSAccountAction, 1, VPSAccountSet{Name: "main", OverageKRWPerGB: 50}, state.Forbidden)
	f.apply("admin", SetVPSAccountAction, 1, VPSAccountSet{Name: "main", OverageKRWPerGB: MaxOverageKRWPerGB + 1}, state.Invalid)
	f.apply("admin", SetVPSAccountAction, 0, VPSAccountSet{Name: "main", OverageKRWPerGB: 60}, state.ConditionFailed)
	f.apply("admin", SetVPSAccountAction, 1, VPSAccountSet{Name: "main", OverageKRWPerGB: 60}, state.Applied)

	page, err := f.p.VPSPage(f.s, f.sessions["admin"], 3, VPSQuery{})
	if err != nil || page.Revision != 2 || len(page.Accounts) != 1 || page.Accounts[0].OverageKRWPerGB != 60 || page.Accounts[0].KeyHint != "0001" || page.Accounts[0].AddedBy != "admin" {
		t.Fatal("account page", page, err)
	}
	public, _ := json.Marshal(page)
	if bytes.Contains(public, []byte("Box")) || bytes.Contains(public, []byte("SECRET")) {
		t.Fatal("sealed credential in the public page")
	}
	if _, err := f.p.VPSPage(f.s, f.sessions["manager"], 3, VPSQuery{}); err == nil {
		t.Fatal("manager read accounts")
	}
	l, _ := f.p.VPSAccounts(f.s)
	a, _ := l.Account("main")
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), "main")
	if cred, err := openStored(a.Credential, key); err != nil || cred.SecretKey != "SECRET" {
		t.Fatal("stored credential does not open", err)
	}
	// Removing the account drops its VPS settings on the next VPS write.
	f.removeProviderAccount("main", state.Applied)
	f.apply("admin", SetVPSAccountAction, 2, VPSAccountSet{Name: "main"}, state.NotMet)
	if l, _ := f.p.VPSAccounts(f.s); len(l.Accounts) != 0 {
		t.Fatal("account not removed")
	}
}

func (f *nodeStorageFixture) vpsReport(r VPSReport, private ed25519.PrivateKey, want state.Code) {
	f.t.Helper()
	r.Schema, r.Cluster, r.Reporter, r.Epoch, r.RootRevision, r.At = 1, f.p.Cluster, [32]byte(private.Public().(ed25519.PublicKey)), f.s.ModuleEpoch(), f.s.Object(VPSKey).Revision, max(r.At, 10)
	r.Signature = ed25519.Sign(private, VPSReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("vps report", r.Action, result.Code, want, err)
	}
	f.s = n
}

func TestVPSAccountSSHKey(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.vpsAccount("main", "iwinv", controlVPSCredential(t, f, "main", f.node))
	// The test credential has no SSH key: nothing to register.
	f.apply("admin", SetVPSAccountAction, 1, VPSAccountSet{Name: "main", SSHKeyID: "K9"}, state.Invalid)
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), "main")
	sealed, err := sealRemembered(f.p.Cluster, "main", fmt.Sprintf("user-%d", f.next+1), vps.Credential{AccessKey: "AK-0002", SecretKey: "S", SSHSeed: strings.Repeat("cd", 32)}, key, f.node)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", PutProviderAccountAction, 1, ProviderAccountPut{Name: "main", Vendor: "iwinv", Features: []string{ProviderVPSManaged}, Credential: &sealed}, state.Applied)
	f.apply("admin", SetVPSAccountAction, 1, VPSAccountSet{Name: "main", SSHKeyID: "K9"}, state.Applied)
	page, _ := f.p.VPSPage(f.s, f.sessions["admin"], 3, VPSQuery{})
	if a := page.Accounts[0]; a.SSHKeyID != "K9" || !strings.HasPrefix(a.SSHPublic, "ssh-ed25519 ") {
		t.Fatalf("account = %+v", a)
	}
	// New servers name no vendor SSH key; without a script the leader
	// installs over SSH with the vendor's login.
	create := VPSServerCreate{Name: "edge-1", Account: "main", Zone: "Z", Image: "I", Flavor: "F", SSHKeys: []string{"K9"}, CapKRW: 1, Port: 8010}
	f.apply("admin", "create-vps-node", 2, create, state.Invalid)
	create.SSHKeys = nil
	voter := create
	voter.Voter = true
	f.apply("admin", "create-vps-node", 2, voter, state.Invalid) // SSH servers never vote
	f.apply("admin", "create-vps-node", 2, create, state.Applied)
	// A new key brings a new SSH key: the registration stops counting
	// without a VPS write.
	f.apply("admin", PutProviderAccountAction, 2, ProviderAccountPut{Name: "main", Vendor: "iwinv", Features: []string{ProviderVPSManaged}, Credential: controlVPSCredential(t, f, "main", f.node)}, state.Applied)
	if l, _ := f.p.VPSAccounts(f.s); l.Accounts[0].SSHKeyID != "" {
		t.Fatal("rotation kept the old ssh key id")
	}
	// The VPS feature cannot be turned off, nor the account removed, while
	// a server uses it.
	f.apply("admin", PutProviderAccountAction, 3, ProviderAccountPut{Name: "main", Vendor: "iwinv", Features: []string{}}, state.Invalid)
	f.removeProviderAccount("main", state.NotMet)
}

func TestVPSServerCreateAndLeaderReport(t *testing.T) {
	f := newNodeStorageFixture(t)
	create := VPSServerCreate{Name: "edge-1", Account: "main", Zone: "KR1-Z01", Image: "PIMAGE-u", Flavor: "F1", Script: "S1", CapKRW: 30000, Port: 8010}
	f.apply("admin", "create-vps-node", 0, create, state.NotMet) // no account yet
	f.vpsAccount("main", "iwinv", controlVPSCredential(t, f, "main", f.node))
	f.apply("manager", "create-vps-node", 1, create, state.Forbidden)
	bad := create
	bad.SSHKeys = []string{"K1"}
	f.apply("admin", "create-vps-node", 1, bad, state.Invalid)
	taken := create
	taken.Name = "node-a"
	f.apply("admin", "create-vps-node", 1, taken, state.NotMet)
	f.apply("admin", "create-vps-node", 1, create, state.Applied)
	f.apply("admin", "create-vps-node", 2, create, state.NotMet)
	f.removeProviderAccount("main", state.NotMet)

	c, _ := f.p.VPS(f.s)
	v, ok := c.Server("edge-1")
	if !ok || v.Phase != VPSCreating || v.Request == "" || v.Tag(f.p.Cluster) != "sfc:68000000:"+v.Request || v.Voter {
		t.Fatalf("server = %+v", v)
	}
	// Only a voter reports, and only a well-formed result.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstalling, InstanceID: "INSTANCE-1", PublicIP: "203.0.113.9"}, f.admin, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstalling, InstanceID: "INSTANCE-1", PublicIP: "10.0.0.1"}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCreateSent, Failure: "X"}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCreateSent}, f.node, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCreateSent}, f.node, state.NotMet) // only once
	if c, _ := f.p.VPS(f.s); c.Servers[0].CreateSentAt == 0 || c.Servers[0].Phase != VPSCreating {
		t.Fatalf("create-sent = %+v", c.Servers[0])
	}
	// A creating record written before instance-created existed has no
	// InstanceID field at all (omitempty); it reads as is and goes on.
	if c, _ := f.p.VPS(f.s); c.Servers[0].InstanceID != "" {
		t.Fatalf("no ID yet = %+v", c.Servers[0])
	} else if raw, err := json.Marshal(c.Servers[0]); err != nil || bytes.Contains(raw, []byte("InstanceID")) {
		t.Fatalf("stored creating record = %s %v", raw, err)
	} else if back, err := schema.Decode[VPSServer](raw); err != nil || !reflect.DeepEqual(back, c.Servers[0]) {
		t.Fatalf("round trip = %+v %v", back, err)
	}
	// The Create's answered instance ID is recorded once, while creating.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: ""}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: "INSTANCE-1", PublicIP: "203.0.113.9"}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: "INSTANCE-1"}, f.node, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: "INSTANCE-1"}, f.node, state.Applied) // the same ID again: idempotent
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: "INSTANCE-2"}, f.node, state.NotMet)  // a different ID: refused
	if c, _ := f.p.VPS(f.s); c.Servers[0].InstanceID != "INSTANCE-1" || c.Servers[0].Phase != VPSCreating {
		t.Fatalf("instance-created = %+v", c.Servers[0])
	}
	// installing must name the recorded instance
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstalling, InstanceID: "INSTANCE-2", PublicIP: "203.0.113.9", Build: testVPSBuild}, f.node, state.NotMet)
	f.vpsReport(VPSReport{Server: "nope", Action: VPSInstalling, InstanceID: "INSTANCE-1", PublicIP: "203.0.113.9", Build: testVPSBuild}, f.node, state.NotMet)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstalling, InstanceID: "INSTANCE-1", PublicIP: "203.0.113.9", Build: testVPSBuild}, f.node, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSFailed, Failure: "TIMEOUT"}, f.node, state.NotMet)
	c, _ = f.p.VPS(f.s)
	if v, _ := c.Server("edge-1"); v.Phase != VPSInstalling || v.InstanceID != "INSTANCE-1" || v.PublicIP != "203.0.113.9" {
		t.Fatalf("after report = %+v", v)
	}
	page, err := f.p.VPSPage(f.s, f.sessions["admin"], 3, VPSQuery{})
	if err != nil || len(page.Servers) != 1 {
		t.Fatal("page servers", page, err)
	}

	// Enrollment: an ingress member attests the source address; the
	// signed create-vps-node is the authority to invite.
	_, newKey, _ := ed25519.GenerateKey(nil)
	pub := newKey.Public().(ed25519.PublicKey)
	peer := config.Peer{Name: "edge-1", Key: hex.EncodeToString(pub), Endpoint: "203.0.113.9:8010"}
	f.memberEnroll(peer, "198.51.100.7", f.node, state.Forbidden) // not from the VPS
	wrong := peer
	wrong.Endpoint = "203.0.113.9:9999"
	f.memberEnroll(wrong, "203.0.113.9", f.node, state.Forbidden)
	f.memberEnroll(peer, "203.0.113.9", f.manager, state.Forbidden) // not a member
	f.memberEnroll(peer, "203.0.113.9", f.node, state.Applied)
	d, _ := f.p.Members(f.s)
	entry, ok := d.Entry(v.NodeID(f.p.Cluster))
	if !ok || entry.Phase != membership.Invited || entry.Peer.Voter || entry.JoinID != v.JoinID() || entry.Peer.Name != "edge-1" {
		t.Fatalf("entry = %+v", entry)
	}
	genesis, _ := d.Entry("node-a")
	inv := membership.Invitation{Schema: 1, Cluster: f.p.Cluster, Admin: f.p.BootstrapKey, Genesis: d.Genesis, Source: genesis.Peer, Target: entry.Peer, JoinID: entry.JoinID, ApprovalRevision: entry.Job.Desired.Revision, MinimumIndex: f.s.Index()}
	inv.Signature = ed25519.Sign(f.node, membership.InvitationBytes(inv))
	forged := inv
	forged.Signature = ed25519.Sign(f.admin, membership.InvitationBytes(inv))
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInvited, Invitation: &forged}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInvited, Invitation: &inv}, f.node, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInvited, Invitation: &inv}, f.node, state.NotMet)
	c, _ = f.p.VPS(f.s)
	if v, _ := c.Server("edge-1"); v.Invitation == nil || v.Invitation.Target.Key != peer.Key {
		t.Fatalf("invitation not stored: %+v", v)
	}
	// Running needs the invited key to be a full member; invited is not.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSRunning}, f.node, state.NotMet)

	invited := f.s
	// The invitation of an installing server dispatches: the catalog is
	// by name, the entry by node id (lab iwtest1 2026-12-05).
	f.memberDispatch(entry.Peer.ID, state.Applied)
	f.s = invited
	defer func() {
		// From the same invited state: once joined, the server must
		// leave the membership before it is deleted.
		f.s = invited
		peer.ID = entry.Peer.ID
		f.vpsJoinAndRemove(t, peer, newKey)
	}()

	// Delete: a server that never joined (only invited) goes at once.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSDeleted}, f.node, state.NotMet) // not deleting
	f.apply("admin", "delete-vps-node", c.Revision, VPSServerSelection{Name: "nope"}, state.NotMet)
	f.apply("manager", "delete-vps-node", c.Revision, VPSServerSelection{Name: "edge-1"}, state.Forbidden)
	f.apply("admin", "delete-vps-node", c.Revision, VPSServerSelection{Name: "edge-1"}, state.Applied)
	c, _ = f.p.VPS(f.s)
	if v, _ := c.Server("edge-1"); v.Phase != VPSDeleting || v.DeleteRequest == "" || v.InstanceID != "INSTANCE-1" {
		t.Fatalf("deleting = %+v", v)
	}
	f.apply("admin", "delete-vps-node", c.Revision, VPSServerSelection{Name: "edge-1"}, state.NotMet) // already deleting
	// The stored invitation no longer joins a server being deleted.
	f.memberDispatch(entry.Peer.ID, state.NotMet)
	if d, _ := f.p.Members(f.s); true {
		e, _ := d.Entry(entry.Peer.ID)
		if why := f.p.MemberDispatchBlocker(f.s, e.Peer.ID, e.Revision, e.Job.Pending.ID, f.s.Index(), [32]byte(f.node.Public().(ed25519.PublicKey))); !strings.Contains(why, "not installing") {
			t.Fatalf("blocker = %q", why)
		}
	}
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSDeleted, InstanceID: "INSTANCE-1"}, f.node, state.Forbidden)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSDeleted}, f.admin, state.Forbidden) // not a voter
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSDeleted}, f.node, state.Applied)
	c, _ = f.p.VPS(f.s)
	if _, ok := c.Server("edge-1"); ok {
		t.Fatal("record not removed")
	}
	f.removeProviderAccount("main", state.Applied)
}

// vpsJoinAndRemove moves the invited edge-1 to a full member (running),
// checks it cannot be deleted while it is one, removes it from the
// membership and deletes it then.
func (f *nodeStorageFixture) vpsJoinAndRemove(t *testing.T, peer config.Peer, private ed25519.PrivateKey) {
	t.Helper()
	id := peer.ID
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	akey := [32]byte(f.node.Public().(ed25519.PublicKey))
	ekey := [32]byte(private.Public().(ed25519.PublicKey))
	steps := 0
	step := func(n membership.Directory, err error) {
		t.Helper()
		steps++
		if err != nil {
			t.Fatal("membership step", steps, err)
		}
		d = n
	}
	base := uint64(1)
	for _, e := range d.Entries {
		base = max(base, e.NativeIndex+1)
	}
	genesis, _ := d.Entry("node-a")
	a := lifecycle.Member{ID: genesis.Peer.ID, Key: akey, Voter: true}
	if d.Runtime != nil {
		t.Fatal("fixture already has a runtime")
	}
	e, _ := d.Entry(id)
	step(d.Dispatch(id, e.Revision, e.Job.Pending.ID, base, akey))
	e, _ = d.Entry(id)
	step(d.Observe(id, e.Revision, e.Job.Pending.ID, base+1, peer))
	e, _ = d.Entry(id)
	ack := membership.Ack{Schema: 1, Cluster: f.p.Cluster, Node: id, JoinID: e.JoinID, Key: ekey, ConfigurationIndex: base + 1, AppliedIndex: base + 1}
	ack.Signature = ed25519.Sign(private, membership.AckBytes(ack))
	step(d.Installed(ack, e.Revision))
	c := lifecycle.Configuration{Index: base + 1, Members: []lifecycle.Member{{ID: id, Key: ekey}, a}} // sorted by ID
	step(d.InstallConfiguration(c))
	f.injectMembers(t, d)

	// A later report than the refused one (its receipt would answer again).
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSRunning, At: 11}, f.node, state.Applied)
	cat, _ := f.p.VPS(f.s)
	if v, _ := cat.Server("edge-1"); v.Phase != VPSRunning {
		t.Fatalf("running = %+v", v)
	}
	f.apply("admin", "delete-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.NotMet) // still a member

	// Stop needs a cordoned, drained member; then the DNS wait, then off.
	stop := VPSServerStop{Name: "edge-1", DNSWaitSeconds: 300}
	f.apply("admin", "stop-vps-node", cat.Revision, VPSServerStop{Name: "edge-1", DNSWaitSeconds: MaxVPSDNSWait + 1}, state.Invalid)
	f.apply("admin", "stop-vps-node", cat.Revision, stop, state.NotMet) // not cordoned
	f.apply("admin", "cordon-node", 0, NodeSelection{ID: id}, state.Applied)
	f.apply("admin", "stop-vps-node", cat.Revision, stop, state.NotMet) // not drained
	drain, err := f.p.PlanNodeDrain(f.s, f.sessions["admin"], 2, NodeDrainQuery{Node: id, Operation: "drain-edge"})
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", "drain-node", drain.Expected, NodeDrainChange{At: drain.At, ID: drain.Node, Operation: drain.Operation, AppsRoot: drain.AppsRoot, Plan: drain.Digest, Jobs: drain.Jobs}, state.Applied)
	f.apply("admin", "start-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.NotMet) // not stopped
	f.apply("admin", "stop-vps-node", cat.Revision, stop, state.Applied)
	cat, _ = f.p.VPS(f.s)
	v, _ := cat.Server("edge-1")
	if v.Phase != VPSStopping || v.PowerRequest == "" || v.StopAfter != v.PhaseAt+300 {
		t.Fatalf("stopping = %+v", v)
	}
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStopped, At: uint64(v.StopAfter - 1)}, f.node, state.NotMet) // DNS wait not over
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStarted, At: uint64(v.StopAfter)}, f.node, state.NotMet)     // not starting
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStopped, At: uint64(v.StopAfter)}, f.node, state.Applied)
	cat, _ = f.p.VPS(f.s)
	f.apply("admin", "start-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStarted, At: uint64(v.StopAfter + 1)}, f.node, state.Applied)
	cat, _ = f.p.VPS(f.s)
	if v, _ := cat.Server("edge-1"); v.Phase != VPSRunning {
		t.Fatalf("started = %+v", v)
	}

	// The monthly cap: the leader stops the server, with no drain, after
	// the DNS wait; it starts again only with a cap above the projection.
	v, _ = cat.Server("edge-1")
	at := v.PhaseAt + 10
	over := &VPSCapStop{At: at, Month: vps.MonthOf(time.Unix(at, 0)), CapKRW: v.CapKRW, SoFarKRW: 1000, ProjectedKRW: v.CapKRW + 5000}
	under := *over
	under.ProjectedKRW = v.CapKRW
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCapped, At: uint64(at), Cap: &under}, f.node, state.Forbidden) // not over the cap
	stale := *over
	stale.CapKRW = v.CapKRW + 1
	stale.ProjectedKRW = v.CapKRW + 6000
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCapped, At: uint64(at), Cap: &stale}, f.node, state.NotMet) // judged against another cap
	// An operator who picked notify keeps the server running.
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: v.CapKRW, CapAction: "drain"}, state.Invalid)
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: v.CapKRW, CapAction: VPSCapNotify}, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCapped, At: uint64(at), Cap: over}, f.node, state.NotMet)
	cat, _ = f.p.VPS(f.s)
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: v.CapKRW}, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCapped, At: uint64(at), Cap: over}, f.node, state.Applied)
	cat, _ = f.p.VPS(f.s)
	v, _ = cat.Server("edge-1")
	if v.Phase != VPSStopping || v.CapStop == nil || *v.CapStop != *over || v.StopAfter != at+VPSCapDNSWait {
		t.Fatalf("cap stopping = %+v", v)
	}
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStopped, At: uint64(v.StopAfter)}, f.node, state.Applied)
	cat, _ = f.p.VPS(f.s)
	if v, _ = cat.Server("edge-1"); v.Phase != VPSCapped {
		t.Fatalf("capped = %+v", v)
	}
	f.apply("admin", "start-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.NotMet) // cap not above the projection
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: 0}, state.Invalid)
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: over.ProjectedKRW}, state.Applied)
	cat, _ = f.p.VPS(f.s)
	f.apply("admin", "start-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.NotMet) // equal is not above
	f.apply("admin", "set-vps-node-cap", cat.Revision, VPSServerCap{Name: "edge-1", CapKRW: over.ProjectedKRW + 1}, state.Applied)
	cat, _ = f.p.VPS(f.s)
	f.apply("admin", "start-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSStarted, At: uint64(v.StopAfter + 1)}, f.node, state.Applied)
	cat, _ = f.p.VPS(f.s)
	if v, _ := cat.Server("edge-1"); v.Phase != VPSRunning || v.CapStop == nil {
		t.Fatalf("restarted after cap = %+v", v)
	}
	if !over.Cleared(at+40*24*3600, over.CapKRW) {
		t.Fatal("a new month does not clear the cap stop")
	}

	// node remove: closure proof, then a configuration without edge-1.
	plan, err := f.p.nodeRemovalPlan(f.s, id)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", "remove-node", plan.Expected, NodeLifecycleChange{ID: id, Operation: "remove-edge", Epoch: plan.Epoch}, state.Applied)
	if d, err = f.p.Members(f.s); err != nil {
		t.Fatal(err)
	}
	topology, _ := d.Topology()
	node, _ := topology.Node(id)
	proof := lifecycle.Proof{Cluster: d.Cluster, Node: id, Operation: node.Pending.ID, Generation: node.Generation, Revision: node.Pending.Revision, ConfigurationIndex: topology.Configuration().Index, Closed: true}
	proof.Signature = ed25519.Sign(private, lifecycle.ProofBytes(proof))
	step(d.ObserveNode(proof))
	step(d.DispatchRemoval("remove-edge", d.Revision, base+1, akey))
	step(d.InstallConfiguration(lifecycle.Configuration{Index: base + 2, Members: []lifecycle.Member{a}}))
	if !d.Gone(id) {
		t.Fatal("edge-1", "not removed")
	}
	f.injectMembers(t, d)
	f.apply("admin", "delete-vps-node", cat.Revision, VPSServerSelection{Name: "edge-1"}, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSDeleted}, f.node, state.Applied)
}

func (f *nodeStorageFixture) memberDispatch(node string, want state.Code) {
	f.t.Helper()
	f.next++
	d, _ := f.p.Members(f.s)
	e, _ := d.Entry(node)
	// The reason the leader logs agrees with the reducer.
	why := f.p.MemberDispatchBlocker(f.s, node, e.Revision, e.Job.Pending.ID, f.s.Index(), [32]byte(f.node.Public().(ed25519.PublicKey)))
	if (why == "") != (want == state.Applied) {
		f.t.Fatalf("dispatch blocker %q for %v", why, want)
	}
	r := MemberReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Action: "dispatch", Node: node, JobID: e.Job.Pending.ID, ConfigurationIndex: f.s.Index(),
		Expected: e.Revision, Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("dispatch-%d", f.next), RootRevision: f.s.Object(MembersKey).Revision}
	r.Signature = ed25519.Sign(f.node, MemberReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("dispatch", result.Code, want, err)
	}
	f.s = n
}

func (f *nodeStorageFixture) injectMembers(t *testing.T, d membership.Directory) {
	t.Helper()
	writes, code := f.p.memberCheckpoint(f.s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.next++
	cmd := state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("mock-members-%d", f.next), Key: MembersKey, Expected: f.s.Object(MembersKey).Revision, Value: "fixture"}
	next, result, err := state.ApplyReduced(f.s, f.s.Index()+1, cmd, f.p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal("members checkpoint", result, err)
	}
	f.s = next
}

var testVPSBuild = &VPSBuild{OS: "linux", Arch: "amd64", SHA256: [32]byte{1}}

func (f *nodeStorageFixture) memberEnroll(peer config.Peer, source string, private ed25519.PrivateKey, want state.Code) {
	f.t.Helper()
	f.next++
	d, _ := f.p.Members(f.s)
	r := MemberReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(private.Public().(ed25519.PublicKey)), Action: "vps-enroll", Node: string(peer.Name), Peer: peer, Source: source,
		Expected: d.Revision, Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("enroll-%d", f.next), RootRevision: f.s.Object(MembersKey).Revision}
	r.Signature = ed25519.Sign(private, MemberReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("vps-enroll", source, result.Code, want, err)
	}
	f.s = n
}

// A failed create goes to deleting by the leader's report alone
// (member-vps-fail-delete-v1), from creating or from an earlier failed.
func TestVPSFailedCreateDeletes(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.vpsAccount("main", "iwinv", controlVPSCredential(t, f, "main", f.node))
	create := VPSServerCreate{Name: "edge-1", Account: "main", Zone: "KR1-Z01", Image: "PIMAGE-u", Flavor: "F1", Script: "S1", CapKRW: 30000, Port: 8010}
	f.apply("admin", "create-vps-node", 1, create, state.Applied)
	create.Name, create.Port = "edge-2", 8011
	f.apply("admin", "create-vps-node", 2, create, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSCreateSent}, f.node, state.Applied)
	f.vpsReport(VPSReport{Server: "edge-2", Action: VPSCreateSent}, f.node, state.Applied)

	// Delete only goes with failed.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSInstanceCreated, InstanceID: "INSTANCE-1", Delete: true}, f.node, state.Forbidden)
	if r := (VPSReport{Server: "edge-1", Action: VPSFailed, Failure: "UNAVAILABLE", Delete: true}); func() bool { cmd, _ := r.Command(); return !cmd.Uses(buildinfo.From(buildinfo.MemberVPSFailDeleteV1)) }() {
		t.Fatal("a failed report with Delete must carry member-vps-fail-delete-v1")
	}

	// From creating: straight to deleting, the failure kept.
	f.vpsReport(VPSReport{Server: "edge-1", Action: VPSFailed, Failure: "UNAVAILABLE", Delete: true}, f.node, state.Applied)
	c, _ := f.p.VPS(f.s)
	if v, _ := c.Server("edge-1"); v.Phase != VPSDeleting || v.Failure != "UNAVAILABLE" || v.DeleteRequest == "" {
		t.Fatalf("failed with delete = %+v", v)
	}
	// Without Delete it stays failed (the 0.1.0 verdict), and a later
	// failed with Delete deletes it.
	f.vpsReport(VPSReport{Server: "edge-2", Action: VPSFailed, Failure: "TIMEOUT"}, f.node, state.Applied)
	c, _ = f.p.VPS(f.s)
	if v, _ := c.Server("edge-2"); v.Phase != VPSFailed {
		t.Fatalf("failed = %+v", v)
	}
	f.vpsReport(VPSReport{Server: "edge-2", Action: VPSFailed, Failure: "TIMEOUT"}, f.node, state.NotMet) // failed again: no
	f.vpsReport(VPSReport{Server: "edge-2", Action: VPSFailed, Failure: "TIMEOUT", Delete: true}, f.node, state.Applied)
	c, _ = f.p.VPS(f.s)
	if v, _ := c.Server("edge-2"); v.Phase != VPSDeleting || v.Failure != "TIMEOUT" {
		t.Fatalf("failed then delete = %+v", v)
	}
	f.vpsReport(VPSReport{Server: "edge-2", Action: VPSDeleted}, f.node, state.Applied)
	if c, _ := f.p.VPS(f.s); len(c.Servers) != 1 {
		t.Fatalf("after deleted = %+v", c.Servers)
	}
}

// vpsTestKey is the fixed data key the control tests seal provider
// credentials with: the reducers never open a sealed credential.
func vpsTestKey(_ []byte, _ string) ([]byte, error) { return bytes.Repeat([]byte{9}, 32), nil }

// testBoxes stands for the voters' stores of the sealed provider payloads:
// Raft keeps only the digest, so a test that opens a stored credential gets the
// payload back here.
var testBoxes sync.Map

func sealRemembered(cluster [32]byte, account, request string, c vps.Credential, key []byte, sealer ed25519.PrivateKey) (vps.SealedCredential, error) {
	s, err := vps.Seal(cluster, account, request, c, key, sealer)
	if err == nil {
		testBoxes.Store(s.Digest, bytes.Clone(s.Box))
	}
	return s, err
}

// openStored opens a provider credential as the voters would: payload from
// the local store by its digest, key from its box.
func openStored(s vps.SealedCredential, key []byte) (vps.Credential, error) {
	if b, ok := testBoxes.Load(s.Digest); ok {
		s.Box = b.([]byte)
	}
	return vps.Open(s, key)
}
