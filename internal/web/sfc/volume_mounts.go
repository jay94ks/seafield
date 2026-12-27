// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// VolumeMount is one server that uses a Volume from away.
type VolumeMount = api.VolumeMount

// ErrNoVolumeMounts: the server's sfcd does not know `volume-mounts`.
var ErrNoVolumeMounts = errors.New("this server's sfcd does not report mounts")

func (c *realConn) VolumeMounts(ctx context.Context, tenant string, q control.VolumeSelector) ([]VolumeMount, error) {
	const m = "volume-mounts"
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return nil, err
	}
	defer done()
	u, free, err := c.lane(ctx, m)
	if err != nil {
		return nil, err
	}
	defer free()
	reply, err := u.VolumeMounts(ctx, c.peer, s, tenant, q)
	if err != nil {
		var e *Error
		out := realError(m, err)
		// An sfcd that does not know the method refuses it as invalid.
		if errors.As(out, &e) && e.Code == CodeInvalid {
			return nil, ErrNoVolumeMounts
		}
		return nil, out
	}
	return reply.Nodes, nil
}

func (c *fakeConn) VolumeMounts(ctx context.Context, tenant string, q control.VolumeSelector) ([]VolumeMount, error) {
	const m = "volume-mounts"
	if err := c.appRead(ctx, m, tenant); err != nil {
		return nil, err
	}
	defer c.unlock()
	if !slices.ContainsFunc(c.f.w.volumes, func(v volumeRow) bool { return v.Tenant == tenant && v.Name == q.ID }) {
		return nil, fail(m, CodeMissing, "")
	}
	return slices.Clone(c.f.w.volumeMounts[tenant+"/"+q.ID]), nil
}

// SetVolumeMounts sets the rows VolumeMounts answers for one Volume (tests).
func (f *Fake) SetVolumeMounts(tenant, volume string, rows []VolumeMount) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.volumeMounts == nil {
		f.w.volumeMounts = map[string][]VolumeMount{}
	}
	f.w.volumeMounts[tenant+"/"+volume] = rows
}
