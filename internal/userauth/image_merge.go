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

var _ = define(api.ImageMergeMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ control.ImageMergeQuery) (control.ImageMergeView, string) {
	v, err := s.Policy.ReadImageMerge(view.State, session, time.Now().Unix())
	if err != nil {
		return control.ImageMergeView{}, "denied"
	}
	return v, "ok"
})

// ImageMerge reads the image-merge book through target.
func (c Client) ImageMerge(ctx context.Context, target sfcp.Peer, session access.Session) (control.ImageMergeView, error) {
	r, err := call(ctx, c, target, session, api.ImageMergeMethod, control.ImageMergeQuery{})
	if err == nil && !r.Valid() {
		return control.ImageMergeView{}, sfcp.ErrFrame
	}
	return r, err
}
