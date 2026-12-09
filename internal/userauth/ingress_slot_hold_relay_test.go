// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// installSecondMember commits node-b of the fixture as an installed member
// through the signed invite and member reports.
func installSecondMember(t *testing.T, f *volumeFileWireFixture) {
	t.Helper()
	peer := config.Peer{ID: f.peers[1].ID, Key: hex.EncodeToString(f.nodes[1].Public[:]), Endpoint: f.peers[1].Endpoint}
	f.change("invite-node", 0, control.NodeInvitation{Peer: peer, JoinID: "hold-relay-b"})
	report := func(action string, edit func(*control.MemberReport, membership.Entry)) {
		t.Helper()
		v := f.read()
		d, err := f.policy.Members(v.State)
		if err != nil {
			t.Fatal(err)
		}
		entry, _ := d.Entry(peer.ID)
		r := control.MemberReport{Schema: 1, Cluster: f.policy.Cluster, Reporter: f.nodes[0].Public, Action: action, Node: peer.ID, Expected: entry.Revision, Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.MembersKey).Revision, RequestID: fmt.Sprintf("hold-member-%s-%d", action, v.State.Index())}
		edit(&r, entry)
		r.Signature = ed25519.Sign(f.nodes[0].Private, control.MemberReportBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		f.submit(cmd)
	}
	report("dispatch", func(r *control.MemberReport, e membership.Entry) {
		r.JobID, r.ConfigurationIndex = e.Job.Pending.ID, f.read().RaftIndex
	})
	report("observe", func(r *control.MemberReport, e membership.Entry) {
		r.JobID, r.ConfigurationIndex, r.Peer = e.Job.Pending.ID, f.read().RaftIndex, peer
	})
	report("installed", func(r *control.MemberReport, e membership.Entry) {
		ack := membership.Ack{Schema: 1, Cluster: f.policy.Cluster, Node: peer.ID, JoinID: e.JoinID, Key: f.nodes[1].Public, ConfigurationIndex: e.NativeIndex, AppliedIndex: f.read().RaftIndex}
		ack.Signature = ed25519.Sign(f.nodes[1].Private, membership.AckBytes(ack))
		r.Ack = &ack
	})
	d, err := f.policy.Members(f.read().State)
	if err != nil || !d.MemberKey(f.nodes[1].Public) {
		t.Fatal("node-b not installed", err)
	}
}

// A hold for another node travels as the user's own signed request: the
// server the user reached relays it, the named node answers it with the
// user's session, and the receiving server never answers it itself.
func TestIngressSlotHoldRelaysUserRequestToNamedNode(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	installSecondMember(t, f)
	owner := f.peers[1].ID
	services := [2]Service{
		{Engine: f.engines[0], Mesh: f.meshes[0], Self: f.nodes[0], Policy: f.policy},
		{Engine: f.engines[1], Mesh: f.meshes[1], Self: f.nodes[1], Policy: f.policy},
	}
	services[0].IngressSlotHoldPeer = func(_ context.Context, node string) (sfcp.Peer, bool, error) {
		if node != owner {
			return sfcp.Peer{}, false, sfcp.ErrAdmission
		}
		p, ok := f.meshes[0].Peer(sfcp.Identity(f.nodes[1].Public))
		if !ok {
			return sfcp.Peer{}, false, sfcp.ErrNotConnected
		}
		return p, false, nil
	}
	services[0].IngressSlotHold = func(context.Context, access.Session, control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
		t.Error("receiving server answered a hold for another node")
		return control.IngressSlotHoldResult{}, sfcp.ErrAdmission
	}
	services[1].IngressSlotHoldPeer = func(_ context.Context, node string) (sfcp.Peer, bool, error) {
		return sfcp.Peer{}, node == owner, nil
	}
	answered := make(chan access.Session, 1)
	services[1].IngressSlotHold = func(_ context.Context, s access.Session, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
		answered <- s
		return control.IngressSlotHoldResult{Schema: 1, Node: op.Node, Action: op.Action}, nil
	}
	for i := range services {
		if err := f.meshes[i].OnManagement(sfcp.User, services[i].handle); err != nil {
			t.Fatal(err)
		}
	}
	f.wait(func() bool { _, ok := f.meshes[0].Peer(sfcp.Identity(f.nodes[1].Public)); return ok })
	got, err := f.client.IngressSlotHold(f.ctx, f.peers[0], f.session, control.IngressSlotHold{Node: owner, Action: "list"})
	if err != nil || got.Node != owner {
		t.Fatal("relayed hold", got, err)
	}
	if s := <-answered; !sameSession(s, f.session) {
		t.Fatal("named node did not answer with the user's session")
	}
	if _, err = f.client.IngressSlotHold(f.ctx, f.peers[0], f.session, control.IngressSlotHold{Node: "node-z", Action: "list"}); err == nil {
		t.Fatal("hold for an unknown node answered")
	}
}
