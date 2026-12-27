// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Like ingress-health, the receiving server answers from its own committed
// state, so it works without a quorum.
var _ = defineLocal(define(api.IngressHealthListMethod, true, func(ctx context.Context, s Service, _ cluster.View, session access.Session, q control.IngressHealthListQuery) (control.IngressHealthList, string) {
	no := func(code, why string, args ...any) (control.IngressHealthList, string) {
		logsub.Warnf(logsub.Ingress, "ingress health list refused (%s): "+why, append([]any{code}, args...)...)
		return control.IngressHealthList{}, code
	}
	if s.IngressHealthLister == nil {
		return no("unavailable", "this server has no ingress module view")
	}
	if !s.Engine.ClusterFeatures().Has(buildinfo.MemberHealthListV1) {
		return no("unavailable", "not every member has %s", buildinfo.MemberHealthListV1)
	}
	list, err := s.IngressHealthLister(ctx, session, q)
	if errors.Is(err, access.ErrDenied) || errors.Is(err, sfcp.ErrAdmission) {
		return no("denied", "%v", err)
	}
	if err != nil {
		return no("unavailable", "%v", err)
	}
	return list, "ok"
}))

var _ = define(api.NodeDrainsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (control.NodeDrains, string) {
	no := func(code, why string, args ...any) (control.NodeDrains, string) {
		logsub.Warnf(logsub.Ingress, "node drains refused (%s): "+why, append([]any{code}, args...)...)
		return control.NodeDrains{}, code
	}
	if !s.Engine.ClusterFeatures().Has(buildinfo.MemberHealthListV1) {
		return no("unavailable", "not every member has %s", buildinfo.MemberHealthListV1)
	}
	out, err := s.Policy.NodeDrains(view.State, session, time.Now().Unix())
	if err != nil {
		return no("denied", "%v", err)
	}
	return out, "ok"
})

// IngressHealthList and NodeDrains: use them only while every member has
// buildinfo.MemberHealthListV1.
func (c Client) IngressHealthList(ctx context.Context, peer sfcp.Peer, session access.Session, q control.IngressHealthListQuery) (control.IngressHealthList, error) {
	if !q.Valid() {
		return control.IngressHealthList{}, sfcp.ErrAdmission
	}
	list, err := call(ctx, c, peer, session, api.IngressHealthListMethod, q)
	if err == nil && list.Schema != 1 {
		return control.IngressHealthList{}, sfcp.ErrFrame
	}
	return list, err
}

func (c Client) NodeDrains(ctx context.Context, peer sfcp.Peer, session access.Session) (control.NodeDrains, error) {
	out, err := call(ctx, c, peer, session, api.NodeDrainsMethod, api.NoParams{})
	if err == nil && out.Schema != 1 {
		return control.NodeDrains{}, sfcp.ErrFrame
	}
	return out, err
}
