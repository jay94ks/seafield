// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) ClusterImages(ctx context.Context, q control.ClusterImagesQuery) (control.ClusterImagesPage, error) {
	return realCall(ctx, c, "cluster-images", func(u userauth.Client, s access.Session) (control.ClusterImagesPage, error) {
		return u.ClusterImages(ctx, c.peer, s, q)
	})
}

func (c *realConn) DiscardClusterImages(ctx context.Context, d control.ClusterImagesDiscard) (control.ClusterImagesDiscarded, error) {
	return realCall(ctx, c, "cluster-images-discard", func(u userauth.Client, s access.Session) (control.ClusterImagesDiscarded, error) {
		return u.DiscardClusterImages(ctx, c.peer, s, d)
	})
}
