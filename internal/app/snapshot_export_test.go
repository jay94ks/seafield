// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/userauth"
)

// The read-only snapshot export (0.1.2.44): a system administrator gets the
// leader's state snapshot, signed manifest and applied index from a voter or,
// through a non-voter, from the leader; no operation is recorded, no master key
// is sent, nothing is written to the cluster, and a narrower session is refused.
func TestSnapshotExportFromEveryMemberWritesNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedMembers(t, ctx, t.TempDir(), admin, 3, 2)
	for _, r := range m.Nodes[:2] {
		for !r.certificateNative().HasMaster() {
			if ctx.Err() != nil {
				t.Fatal("voter never received the master key")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// The cluster is not exportable until an administrator turns it on: every
	// member refuses, and a refused export sends nothing.
	for i := range m.Nodes {
		var refused bytes.Buffer
		if _, err := m.client.SnapshotExport(ctx, m.Peer(i), m.session, func(userauth.ClusterBackupReply) error { return nil }, &refused); err == nil || refused.Len() != 0 {
			t.Fatalf("export from %d while the setting is off: %d bytes, %v", i, refused.Len(), err)
		}
	}
	setExportable := func(expected uint64, on bool) { setClusterExportable(t, ctx, m, expected, on) }
	setExportable(0, true)
	before, err := m.Nodes[0].Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Nodes {
		var snapshot bytes.Buffer
		var ready userauth.ClusterBackupReply
		reply, err := m.client.SnapshotExport(ctx, m.Peer(i), m.session, func(r userauth.ClusterBackupReply) error {
			ready = r
			return nil
		}, &snapshot)
		if err != nil {
			t.Fatal("snapshot export from", i, err)
		}
		mf := reply.Manifest
		if mf == nil || ready.Manifest == nil || ready.Master != nil || reply.Master != nil {
			t.Fatalf("export from %d: manifest %v master %v", i, mf, reply.Master)
		}
		if mf.Cluster != m.Cluster || mf.Operation != userauth.SnapshotExportOperation || mf.User != "admin" || mf.RaftIndex == 0 || mf.Admin == ([32]byte{}) || mf.TrustRoot == ([32]byte{}) || len(mf.Members) != 3 {
			t.Fatalf("manifest from %d: %+v", i, mf)
		}
		if uint64(snapshot.Len()) != mf.SnapshotSize {
			t.Fatalf("export from %d: %d bytes, manifest says %d", i, snapshot.Len(), mf.SnapshotSize)
		}
		if _, _, err := cluster.ReadSnapshot(m.Cluster, bytes.NewReader(snapshot.Bytes())); err != nil {
			t.Fatal("the exported bytes are not a snapshot:", err)
		}
	}
	// Nothing was written: no operation record, and the log did not grow.
	after, err := m.Nodes[0].Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if after.RaftIndex != before.RaftIndex {
		t.Fatalf("the export wrote to the cluster: raft index %d -> %d", before.RaftIndex, after.RaftIndex)
	}
	// A narrower session is refused and receives nothing.
	narrow := m.session
	narrow.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	signed := false
	for _, n := range m.Nodes {
		if n.Identity.Public == narrow.Issuer {
			narrow.Signature = ed25519.Sign(n.Identity.Private, access.SessionBytes(narrow))
			signed = true
		}
	}
	if !signed {
		t.Fatal("no node issued the session")
	}
	// Turned off again, a new export is refused.
	cat, err := m.Nodes[0].controlPolicy.Catalog(after.State)
	if err != nil {
		t.Fatal(err)
	}
	setExportable(cat.Export().Revision, false)
	var offAgain bytes.Buffer
	if _, err := m.client.SnapshotExport(ctx, m.Peer(0), m.session, func(userauth.ClusterBackupReply) error { return nil }, &offAgain); err == nil || offAgain.Len() != 0 {
		t.Fatalf("export after turning it off: %d bytes, %v", offAgain.Len(), err)
	}
	var got bytes.Buffer
	_, err = m.client.SnapshotExport(ctx, m.Peer(0), narrow, func(userauth.ClusterBackupReply) error { return nil }, &got)
	if err == nil || got.Len() != 0 {
		t.Fatalf("a narrower session got %d bytes: %v", got.Len(), err)
	}
}

// setClusterExportable turns the cluster's exportable setting on or off
// through the real operation path of the first node.
func setClusterExportable(t *testing.T, ctx context.Context, m *managedVoters, expected uint64, on bool) {
	t.Helper()
	raw, err := control.ChangeBytes(control.ExportableAction, "admin", expected, access.ExportPolicyChange{On: on})
	if err != nil {
		t.Fatal(err)
	}
	var change control.Change
	_ = json.Unmarshal(raw, &change)
	op, err := m.client.Prepare(ctx, m.Peer(0), m.session, "exportable-"+strconv.FormatBool(on)+"-"+strconv.FormatUint(expected, 10), change)
	if err != nil {
		t.Fatal("prepare set-exportable", err)
	}
	reply, err := m.client.Operation(ctx, m.Peer(0), op, false)
	if err != nil || reply.Result == nil || reply.Result.Code != state.Applied {
		t.Fatalf("set-exportable %v: %+v %v", on, reply.Result, err)
	}
}
