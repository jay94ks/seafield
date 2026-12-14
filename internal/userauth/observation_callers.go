// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/observability"
)

// observationReads counts, per user method, how often its handler asked for
// the node observations (each ask waits for every server to sync). The keys
// are registered method names only (the dispatcher looks the rule up first),
// so the map is as small as the fixed method set.
var observationReads struct {
	mu sync.Mutex
	n  map[string]*atomic.Uint64
}

// countObservationReads returns s with NodeObservations counting each call
// under method.
func countObservationReads(s Service, method string) Service {
	inner := s.NodeObservations
	if inner == nil {
		return s
	}
	// Resolved once, before the handler runs: calls inside one request may
	// run concurrently, so nothing here is assigned lazily.
	observationReads.mu.Lock()
	if observationReads.n == nil {
		observationReads.n = map[string]*atomic.Uint64{}
	}
	c := observationReads.n[method]
	if c == nil {
		c = new(atomic.Uint64)
		observationReads.n[method] = c
	}
	observationReads.mu.Unlock()
	s.NodeObservations = func(ctx context.Context, v cluster.View) ([]observability.Report, []string, error) {
		c.Add(1)
		return inner(ctx, v)
	}
	return s
}

// ObservationReads returns the per-method counts since the process started,
// for node diagnostics: it shows which query keeps asking for observations.
func ObservationReads() map[string]uint64 {
	observationReads.mu.Lock()
	defer observationReads.mu.Unlock()
	out := make(map[string]uint64, len(observationReads.n))
	for k, c := range observationReads.n {
		out[k] = c.Load()
	}
	return out
}
