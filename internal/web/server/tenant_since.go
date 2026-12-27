// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"sync"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// tenantSeen is the record revision each tenant had when its creation time
// was last read: a tenant made again under its name has a new revision.
type tenantSeen struct {
	mu       sync.Mutex
	revision map[string]uint64
}

// syncTenantViews is syncTenantSince for a screen that lists tenants: it asks
// only when one of them changed since the last answer.
func (s *Server) syncTenantViews(ctx context.Context, c sfc.Conn, tenants []sfc.TenantView) error {
	s.seen.mu.Lock()
	changed := false
	for _, t := range tenants {
		changed = changed || s.seen.revision[t.ID] != t.Revision
	}
	s.seen.mu.Unlock()
	if !changed {
		return nil
	}
	if err := s.syncTenantSince(ctx, c); err != nil {
		if errors.Is(err, errNoTenantSince) {
			return nil
		}
		return err
	}
	s.seen.mu.Lock()
	defer s.seen.mu.Unlock()
	if s.seen.revision == nil {
		s.seen.revision = map[string]uint64{}
	}
	for _, t := range tenants {
		s.seen.revision[t.ID] = t.Revision
	}
	return nil
}

// errNoTenantSince is an sfcd without the tenant-since read. No tenant name
// has been used again on such a cluster.
var errNoTenantSince = errors.New("sfcd has no tenant-since read")

// syncTenantSince removes the web rows an earlier tenant of a reused name
// left. Nothing of a tenant may be shown or sent while it fails, except with
// errNoTenantSince.
func (s *Server) syncTenantSince(ctx context.Context, c sfc.Conn) error {
	since, err := c.TenantSince(ctx)
	if errors.Is(err, sfc.ErrInvalid) {
		s.log.Debug("tenant creation times", "err", err)
		return errNoTenantSince
	}
	if err != nil {
		return err
	}
	changed, err := s.opt.Store.SyncTenantSince(since)
	for _, tenant := range changed {
		s.log.Info("removed the rows of an earlier tenant", "tenant", tenant)
	}
	return err
}
