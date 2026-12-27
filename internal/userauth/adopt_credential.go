// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func validAdoptCredential(q api.AdoptCredentialQuery) bool {
	return q.OldID != "" && len(q.OldID) <= 256 && q.BundleID != "" && len(q.BundleID) <= 128 && len(q.Data) > 0 && len(q.Data) <= exportbundle.MaxAdoptData["user-credentials"] && validBoxes(q.ImportCluster, q.ImportEpoch, q.Boxes)
}

var _ = define(api.AdoptCredentialMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.AdoptCredentialQuery) (api.AdoptCredentialReply, string) {
	if !s.manageCluster(view, session) {
		return api.AdoptCredentialReply{}, "denied"
	}
	if !validAdoptCredential(q) {
		logsub.Infof(logsub.Vault, "adopt-credential: the request is malformed")
		return api.AdoptCredentialReply{}, "invalid"
	}
	if s.CredentialAdopter == nil {
		logsub.Warnf(logsub.Vault, "adopt-credential: this server cannot store builtin credentials (it is not a voter)")
		return api.AdoptCredentialReply{}, "unavailable"
	}
	return s.CredentialAdopter(ctx, view, q)
})

// AdoptCredential stores one exported verifier on the leader.
func (c Client) AdoptCredential(ctx context.Context, peer sfcp.Peer, session access.Session, q api.AdoptCredentialQuery) (api.AdoptCredentialReply, error) {
	return call(ctx, c, peer, session, api.AdoptCredentialMethod, q)
}
