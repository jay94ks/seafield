// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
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
	var got bytes.Buffer
	_, err = m.client.SnapshotExport(ctx, m.Peer(0), narrow, func(userauth.ClusterBackupReply) error { return nil }, &got)
	if err == nil || got.Len() != 0 {
		t.Fatalf("a narrower session got %d bytes: %v", got.Len(), err)
	}
}
