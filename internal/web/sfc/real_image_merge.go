// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) ImageMerge(ctx context.Context) (control.ImageMergeView, error) {
	return realCall(ctx, c, "image-merge", func(u userauth.Client, s access.Session) (control.ImageMergeView, error) {
		return u.ImageMerge(ctx, c.peer, s)
	})
}
