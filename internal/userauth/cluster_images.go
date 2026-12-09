// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// clusterImagesRead checks the session for node's store and the store's
// server, as node logs do.
func (s Service) clusterImagesRead(view cluster.View, session access.Session, node string, system bool) (control.NodeDiagnosticsRead, string) {
	if !s.manageCluster(view, session) {
		return control.NodeDiagnosticsRead{}, "denied"
	}
	if system {
		c, err := s.Policy.Catalog(view.State)
		if err != nil {
			return control.NodeDiagnosticsRead{}, "unavailable"
		}
		if !c.SystemAllowed(session.User) {
			return control.NodeDiagnosticsRead{}, "denied"
		}
	}
	read, err := s.Policy.ReadNodeDiagnostics(view.State, session, time.Now().Unix(), node, "")
	if err != nil {
		return control.NodeDiagnosticsRead{}, "denied"
	}
	if s.ClusterImages == nil {
		return control.NodeDiagnosticsRead{}, "unavailable"
	}
	return read, ""
}

var _ = define(api.ClusterImagesMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.ClusterImagesQuery) (control.ClusterImagesPage, string) {
	if !q.Valid() {
		return control.ClusterImagesPage{}, "invalid"
	}
	read, refused := s.clusterImagesRead(view, session, q.Node, false)
	if refused != "" {
		return control.ClusterImagesPage{}, refused
	}
	raw, err := s.ClusterImages(ctx, control.ClusterImagesRead{Read: read, Query: &q})
	page, ok := raw.(control.ClusterImagesPage)
	if err != nil || !ok || !page.Valid(q) {
		return control.ClusterImagesPage{}, "unavailable"
	}
	return page, "ok"
})

var _ = define(api.ClusterImagesDiscardMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, d control.ClusterImagesDiscard) (control.ClusterImagesDiscarded, string) {
	if !d.Valid() {
		return control.ClusterImagesDiscarded{}, "invalid"
	}
	read, refused := s.clusterImagesRead(view, session, d.Node, true)
	if refused != "" {
		return control.ClusterImagesDiscarded{}, refused
	}
	raw, err := s.ClusterImages(ctx, control.ClusterImagesRead{Read: read, Discard: &d})
	done, ok := raw.(control.ClusterImagesDiscarded)
	if err != nil || !ok || !done.Valid(d) {
		return control.ClusterImagesDiscarded{}, "unavailable"
	}
	return done, "ok"
})

// ClusterImages lists one page of node's shared image blobs.
func (c Client) ClusterImages(ctx context.Context, peer sfcp.Peer, session access.Session, q control.ClusterImagesQuery) (control.ClusterImagesPage, error) {
	if !q.Valid() {
		return control.ClusterImagesPage{}, access.ErrInvalid
	}
	page, err := call(ctx, c, peer, session, api.ClusterImagesMethod, q)
	if err == nil && !page.Valid(q) {
		return control.ClusterImagesPage{}, sfcp.ErrAdmission
	}
	return page, err
}

// DiscardClusterImages removes node's unreferenced shared blobs now.
func (c Client) DiscardClusterImages(ctx context.Context, peer sfcp.Peer, session access.Session, d control.ClusterImagesDiscard) (control.ClusterImagesDiscarded, error) {
	if !d.Valid() {
		return control.ClusterImagesDiscarded{}, access.ErrInvalid
	}
	done, err := call(ctx, c, peer, session, api.ClusterImagesDiscardMethod, d)
	if err == nil && !done.Valid(d) {
		return control.ClusterImagesDiscarded{}, sfcp.ErrAdmission
	}
	return done, err
}
