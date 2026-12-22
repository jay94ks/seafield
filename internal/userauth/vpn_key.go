// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func validVPNKey(q api.VPNKeyQuery) bool {
	if !lifecycle.ValidID(q.Node) {
		return false
	}
	switch q.Op {
	case api.VPNKeyStart:
		return q.Request == "" && (q.Command == api.VPNKeyCreate || q.Command == api.VPNKeyRecreate || q.Command == api.VPNKeyDestroy)
	case api.VPNKeyShow:
		return q.Request == "" && q.Command == ""
	case api.VPNKeyStatus, api.VPNKeyCancel:
		return len(q.Request) >= 8 && len(q.Request) <= 64
	}
	return false
}

// VPNKeyMethod: a system administrator starts, looks at or cancels a command of
// the server key of the node that serves a VPN entrance, or shows what its sfvd
// reported. The command is kept by that node, in memory; nothing is written to
// Raft (only sfvd holds the key).
var _ = define(api.VPNKeyMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VPNKeyQuery) (api.VPNKeyReply, string) {
	if !validVPNKey(q) {
		logsub.Changed(logsub.Vault, "vpn-key/user-invalid", "vpn-key: the question is malformed (node, operation or request id)")
		return api.VPNKeyReply{}, "invalid"
	}
	owner, err := s.Policy.NodeDirsRead(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		logsub.Changed(logsub.Vault, "vpn-key/user-denied", "vpn-key: denied: the session is not a system administrator or node %s is not a member", q.Node)
		return api.VPNKeyReply{}, "denied"
	}
	if s.VPNKeyer == nil {
		logsub.Changed(logsub.Vault, "vpn-key/user-unavailable", "vpn-key: this server cannot ask nodes")
		return api.VPNKeyReply{}, "unavailable"
	}
	out, err := s.VPNKeyer(ctx, q, owner)
	if err != nil {
		logsub.Changed(logsub.Vault, "vpn-key/user-unavailable", "vpn-key: node %s could not be asked: %v", q.Node, err)
		return api.VPNKeyReply{}, "unavailable"
	}
	logsub.ClearChanged(logsub.Vault, "vpn-key/user-unavailable")
	return out, "ok"
})

// VPNKey starts, looks at or cancels a command of a node's server key, or shows it.
func (c Client) VPNKey(ctx context.Context, peer sfcp.Peer, session access.Session, q api.VPNKeyQuery) (api.VPNKeyReply, error) {
	return call(ctx, c, peer, session, api.VPNKeyMethod, q)
}
