// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// IngressesMethod reads ingress mappings, blocks, node summaries and a
// server's gateways. The observer asks each owner server; the reply is kept
// only when the leader's current page still selects the same rows.
var _ = define(api.IngressesMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.IngressQuery) (control.IngressPage, string) {
	if s.IngressObserver == nil {
		return control.IngressPage{}, "unavailable"
	}
	page, err := s.IngressObserver(ctx, control.IngressRead{Session: session, Query: q, At: time.Now().Unix(), Index: view.State.Index()})
	if err != nil {
		if errors.Is(err, access.ErrDenied) || errors.Is(err, sfcp.ErrAdmission) {
			return control.IngressPage{}, "denied"
		}
		return control.IngressPage{}, "unavailable"
	}
	latest, err := s.Engine.Read(ctx, true)
	if err != nil || latest.Local {
		return control.IngressPage{}, "unavailable"
	}
	current, err := s.Policy.IngressPage(latest.State, session, time.Now().Unix(), q)
	if err != nil || !page.SameSelection(current) {
		return control.IngressPage{}, "denied"
	}
	return page, "ok"
})

// IngressListMethod reads up to IngressListMax mappings with their state. One
// latest read after the owners answered must still select the same rows.
var _ = define(api.IngressListMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.IngressListQuery) (control.IngressList, string) {
	no := func(code, why string, args ...any) (control.IngressList, string) {
		logsub.Warnf(logsub.Ingress, "ingress list refused (%s): "+why, append([]any{code}, args...)...)
		return control.IngressList{}, code
	}
	if s.IngressLister == nil {
		return no("unavailable", "this server has no ingress module view")
	}
	if !s.Engine.ClusterFeatures().Has(buildinfo.MemberIngressListV1) {
		return no("unavailable", "not every member has %s", buildinfo.MemberIngressListV1)
	}
	list, err := s.IngressLister(ctx, control.IngressListRead{Session: session, Query: q})
	if err != nil {
		if errors.Is(err, access.ErrDenied) || errors.Is(err, sfcp.ErrAdmission) {
			return no("denied", "%v", err)
		}
		return no("unavailable", "%v", err)
	}
	latest, err := s.Engine.Read(ctx, true)
	if err != nil || latest.Local {
		return no("unavailable", "no latest read to check the selection with: %v", err)
	}
	limit := len(list.Mappings)
	if limit == 0 {
		limit = control.IngressListMax
	}
	current, err := s.Policy.IngressList(latest.State, session, time.Now().Unix(), q, limit)
	if err != nil || !list.SameSelection(current) {
		return no("denied", "the selection or the authority changed while reading: %v", err)
	}
	return list, "ok"
})

// IngressList is the ingress-list read. Use it only while every member has
// buildinfo.MemberIngressListV1.
func (c Client) IngressList(ctx context.Context, peer sfcp.Peer, session access.Session, q control.IngressListQuery) (control.IngressList, error) {
	if !q.Valid() {
		return control.IngressList{}, sfcp.ErrAdmission
	}
	list, err := call(ctx, c, peer, session, api.IngressListMethod, q)
	if err != nil {
		return control.IngressList{}, err
	}
	if list.Schema != 1 || list.Index == 0 || len(list.Mappings) > control.IngressListMax {
		return control.IngressList{}, sfcp.ErrFrame
	}
	for _, row := range list.Mappings {
		if row.Key == "" || row.Generation == 0 || q.Node != "" && !sameNode(row.Node, q.Node) || q.Tenant != "" && row.Tenant != q.Tenant || q.App != "" && row.App != q.App {
			return control.IngressList{}, sfcp.ErrFrame
		}
	}
	return list, nil
}

func (c Client) Ingresses(ctx context.Context, peer sfcp.Peer, session access.Session, q control.IngressQuery) (control.IngressPage, error) {
	if !q.Valid() {
		return control.IngressPage{}, sfcp.ErrAdmission
	}
	page, err := call(ctx, c, peer, session, api.IngressesMethod, q)
	if err != nil {
		return control.IngressPage{}, err
	}
	if page.Schema != 1 || page.Index == 0 || len(page.Mappings) > 1 {
		return control.IngressPage{}, sfcp.ErrFrame
	}
	for _, row := range page.Mappings {
		if row.Key == "" || row.Generation == 0 || q.Node != "" && !sameNode(row.Node, q.Node) || q.Tenant != "" && row.Tenant != q.Tenant || q.App != "" && row.App != q.App || q.Key != "" && row.Key != q.Key {
			return control.IngressPage{}, sfcp.ErrFrame
		}
	}
	return page, nil
}
