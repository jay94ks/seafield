// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

type lifetimesView struct {
	AccessTokenSeconds  int64 `json:"accessTokenSeconds"`
	RefreshTokenSeconds int64 `json:"refreshTokenSeconds"`
}

type rangeView struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
}

type accessPolicyView struct {
	Supported bool   `json:"supported"`
	Revision  uint64 `json:"revision"`
	lifetimesView
	Effective lifetimesView `json:"effective"`
	Defaults  lifetimesView `json:"defaults"`
	Limits    struct {
		Access  rangeView `json:"access"`
		Refresh rangeView `json:"refresh"`
	} `json:"limits"`
}

// GET /system/access-policy: the cluster's token lifetimes (whoami
// Access). Changing them is POST /ops set-access-policy (system
// administrator), payload access.AccessPolicyChange.
func (s *Server) handleAccessPolicy(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (accessPolicyView, error) {
		who, err := c.Whoami(ctx)
		if err != nil {
			return accessPolicyView{}, err
		}
		var v accessPolicyView
		var p access.AccessPolicy
		if who.Access != nil {
			v.Supported, p = true, *who.Access
		}
		v.Revision = p.Revision
		v.lifetimesView = lifetimesView{p.AccessTokenSeconds, p.RefreshTokenSeconds}
		v.Effective = lifetimesView{p.AccessTokenLifetime(), p.RefreshTokenLifetime()}
		v.Defaults = lifetimesView{access.AccessTokenDefaultSeconds, access.RefreshTokenDefaultSeconds}
		v.Limits.Access = rangeView{access.AccessTokenMinSeconds, access.AccessTokenMaxSeconds}
		v.Limits.Refresh = rangeView{access.RefreshTokenMinSeconds, access.RefreshTokenMaxSeconds}
		return v, nil
	})
}
