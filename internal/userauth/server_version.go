// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func localServerVersion() api.ServerVersion {
	src := buildinfo.Source()
	return api.ServerVersion{Version: buildinfo.Version(), Protocol: 1, Commit: src.Commit, BuildTime: src.Time}
}
func (c Client) ServerVersion(ctx context.Context, target sfcp.Peer) (api.ServerVersion, error) {
	body, err := sessionlessRequest(api.ServerVersionMethod, api.NoParams{})
	if err != nil {
		return api.ServerVersion{}, err
	}
	reply, _, err := c.exchange(ctx, target, func(*sfcp.Session) (Envelope, error) { return Envelope{Body: body}, nil }, false)
	if err != nil {
		return api.ServerVersion{}, err
	}
	v, ok := replyData[api.ServerVersion](reply)
	if !ok || v.Version == "" || v.Protocol != 1 || len(v.Commit) > 128 || len(v.BuildTime) > 128 {
		return api.ServerVersion{}, sfcp.ErrAdmission
	}
	return v, nil
}

// loginLifetime is the Lifetime a login challenge to target carries.
func (c Client) loginLifetime(ctx context.Context, target sfcp.Peer) int64 {
	if c.SessionLifetime == 0 {
		return 0
	}
	return c.SessionLifetime
}
