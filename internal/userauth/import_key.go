// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.ImportKeyMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, _ api.ImportKeyQuery) (api.ImportKeyReply, string) {
	if !s.manageCluster(view, session) {
		return api.ImportKeyReply{}, "denied"
	}
	k, err := s.Policy.ImportKey(view.State)
	if err != nil {
		logsub.Warnf(logsub.Vault, "import-key: the import key book is unreadable: %v", err)
		return api.ImportKeyReply{}, "unavailable"
	}
	reply := api.ImportKeyReply{Open: k.Open, Epoch: k.Epoch, Revision: k.Revision}
	if !k.Open {
		return reply, "ok"
	}
	if s.ImportKeyDeriver == nil {
		logsub.Warnf(logsub.Vault, "import-key: this server cannot derive the import key (it is not a voter)")
		return api.ImportKeyReply{}, "unavailable"
	}
	key, err := s.ImportKeyDeriver(ctx, k.Epoch)
	if err != nil {
		logsub.Warnf(logsub.Vault, "import-key: this voter has no master key to derive the epoch %d key from: %v", k.Epoch, err)
		return api.ImportKeyReply{}, "unavailable"
	}
	defer key.Destroy()
	reply.Public = key.Public()
	reply.Fingerprint = exportseal.Fingerprint(reply.Public)
	return reply, "ok"
})

// ImportKey reads the cluster's import state and, while it is open, the key
// to seal an export to.
func (c Client) ImportKey(ctx context.Context, peer sfcp.Peer, session access.Session) (api.ImportKeyReply, error) {
	r, err := call(ctx, c, peer, session, api.ImportKeyMethod, api.ImportKeyQuery{})
	if err != nil {
		return api.ImportKeyReply{}, err
	}
	if r.Open != (r.Public != [32]byte{}) || r.Open != (r.Fingerprint != "") || r.Open && r.Fingerprint != exportseal.Fingerprint(r.Public) || r.Open && r.Epoch == 0 {
		return api.ImportKeyReply{}, sfcp.ErrFrame
	}
	return r, nil
}
