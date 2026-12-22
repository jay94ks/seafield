// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	vpnanswer "github.com/jay94ks/seafield/internal/vpnd/answer"
)

// vpnKeyRequest is what a voter asks the node that serves a VPN entrance.
type vpnKeyRequest struct {
	Schema  uint8
	Cluster [32]byte
	Op      string
	Command string `json:",omitempty"`
	Request string `json:",omitempty"`
}

type vpnKeyReply struct {
	Schema uint8
	Reply  api.VPNKeyReply
}

// vpnKeys is this node's server key state: the command of its sfvd and what
// sfvd last reported. One per runtime, made on first use. It is memory only.
func (r *Runtime) vpnKeys() *vpnanswer.ServerKey {
	r.vpnKeyringOnce.Do(func() { r.vpnKeyring = &vpnanswer.ServerKey{} })
	return r.vpnKeyring
}

func vpnKeyRefused(key, format string, args ...any) error {
	logsub.Changed(logsub.SFCP, "vpn-key/"+key, "vpn-key refused: "+format, args...)
	return sfcp.ErrAdmission
}

// localVPNKey does the operation on this node's server key state.
func (r *Runtime) localVPNKey(_ context.Context, q vpnKeyRequest) (api.VPNKeyReply, error) {
	k := r.vpnKeys()
	held, online := k.Held()
	show := func() api.VPNKeyReply {
		out := api.VPNKeyReply{Online: online}
		if online {
			out.Reported = held.Reported
			out.Current, out.PublicKey, out.SFVD, out.Protocols = held.KeyID, held.Key, held.SFVD, held.Protocols
		}
		return out
	}
	reply := func(c vpnanswer.Command) api.VPNKeyReply {
		out := show()
		out.Request, out.State, out.Command, out.KeyID, out.Reason = c.ID, c.State, c.Command, c.KeyID, c.Reason
		return out
	}
	switch q.Op {
	case api.VPNKeyShow:
		return show(), nil
	case api.VPNKeyStart:
		if !online {
			out := show()
			out.State, out.Reason = "refused", "this node's sfvd has not asked lately: it is not running or not connected"
			return out, nil
		}
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return api.VPNKeyReply{}, err
		}
		id := hex.EncodeToString(raw[:])
		before := held.KeyID
		if err := k.Request(id, q.Command); err != nil {
			if errors.Is(err, vpnanswer.ErrCommandBusy) {
				out := show()
				out.State, out.Reason, out.Before = "refused", err.Error(), before
				return out, nil
			}
			return api.VPNKeyReply{}, err
		}
		logsub.Infof(logsub.SFCP, "vpn: the command %s of this node's server key was asked for (%s)", q.Command, id)
		out := reply(k.Status(id))
		out.Before = before
		return out, nil
	case api.VPNKeyStatus:
		return reply(k.Status(q.Request)), nil
	case api.VPNKeyCancel:
		return reply(k.Cancel(q.Request)), nil
	}
	return api.VPNKeyReply{}, errors.New("unknown operation")
}

// serveVPNKey answers purpose 45 for the voters of the cluster (the node an
// administrator spoke to asks on behalf of one it has already authorized).
func (r *Runtime) serveVPNKey() error {
	return r.Mesh.OnVPNKey(func(ctx context.Context, s *sfcp.Session, body []byte) ([]byte, error) {
		q, err := schema.Decode[vpnKeyRequest](body)
		switch {
		case err != nil || q.Schema != 1:
			return nil, vpnKeyRefused("request", "the request is not understood")
		case q.Cluster != r.controlPolicy.Cluster:
			return nil, vpnKeyRefused("cluster", "the question is for another cluster")
		case q.Op != api.VPNKeyStart && q.Op != api.VPNKeyStatus && q.Op != api.VPNKeyCancel && q.Op != api.VPNKeyShow:
			return nil, vpnKeyRefused("request", "the operation is not known")
		case q.Op == api.VPNKeyStart && q.Command != api.VPNKeyCreate && q.Command != api.VPNKeyRecreate && q.Command != api.VPNKeyDestroy:
			return nil, vpnKeyRefused("request", "the command is not known")
		case (q.Op == api.VPNKeyStatus || q.Op == api.VPNKeyCancel) && (len(q.Request) < 8 || len(q.Request) > 64):
			return nil, vpnKeyRefused("request", "the request id is malformed")
		}
		view, err := r.physicalOwners()[0].currentView(ctx)
		if err != nil || view.Local {
			return nil, vpnKeyRefused("view", "this node has no current committed view to judge the asker by")
		}
		members, err := r.controlPolicy.Members(view.State)
		if err != nil {
			return nil, vpnKeyRefused("view", "the member list is unreadable")
		}
		// What sfvd reported (show) is no secret and any member that serves a
		// `vpn config` may ask it; a command is asked on behalf of an
		// administrator by a voter only.
		if asker := [32]byte(s.Peer().Key); q.Op == api.VPNKeyShow && !members.MemberKey(asker) {
			return nil, vpnKeyRefused("asker", "the asking node is not a member")
		} else if q.Op != api.VPNKeyShow && !members.VoterKey(asker) {
			return nil, vpnKeyRefused("asker", "the asking node is not a voter")
		}
		logsub.ClearChanged(logsub.SFCP, "vpn-key/request")
		out, err := r.localVPNKey(ctx, q)
		if err != nil {
			return nil, err
		}
		return json.Marshal(vpnKeyReply{Schema: 1, Reply: out})
	})
}

// requestVPNKey is the answer of the vpn-key user method (and what `vpn config` asks each entrance): this node
// answers for itself; any other node is asked over SFCP.
func (r *Runtime) requestVPNKey(ctx context.Context, q api.VPNKeyQuery, owner [32]byte) (api.VPNKeyReply, error) {
	req := vpnKeyRequest{Schema: 1, Cluster: r.controlPolicy.Cluster, Op: q.Op, Command: q.Command, Request: q.Request}
	if owner == r.commandIdentity().Public || owner == r.Identity.Public {
		return r.localVPNKey(ctx, req)
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member || peer.ID != q.Node {
		return api.VPNKeyReply{}, vpnKeyRefused("node", "node %s is not a reachable member under the key the cluster knows it by", q.Node)
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		logsub.Changed(logsub.SFCP, "vpn-key/dial", "vpn-key: cannot reach node %s: %v", q.Node, err)
		return api.VPNKeyReply{}, err
	}
	logsub.ClearChanged(logsub.SFCP, "vpn-key/dial")
	raw, _ := json.Marshal(req)
	body, err := session.CallVPNKey(ctx, raw)
	if err != nil {
		logsub.Changed(logsub.SFCP, "vpn-key/call", "vpn-key: node %s did not answer: %v", q.Node, err)
		return api.VPNKeyReply{}, err
	}
	logsub.ClearChanged(logsub.SFCP, "vpn-key/call")
	reply, err := schema.Decode[vpnKeyReply](body)
	if err != nil || reply.Schema != 1 {
		return api.VPNKeyReply{}, vpnKeyRefused("reply", "node %s sent an answer that is not understood", q.Node)
	}
	return reply.Reply, nil
}
