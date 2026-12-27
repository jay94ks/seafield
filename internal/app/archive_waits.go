// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/observability"
)

// archiveWaits are the archives this node waits on and why, for its host
// observation. A wait is an observation: it is kept in memory, written to no
// Raft and no disk, and the next pass of a still waiting step sets it again.
type archiveWaits struct {
	mu sync.Mutex
	m  map[string]observability.ArchiveWait
}

const archiveKeyMissingCode = "ARCHIVE_KEY_MISSING"

func archiveWaitKey(tenant, id string) string { return tenant + "/" + id }

// set records (or, with an empty code, clears) the wait of one archive.
func (w *archiveWaits) set(tenant, id, code string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if code == "" {
		delete(w.m, archiveWaitKey(tenant, id))
		return
	}
	if w.m == nil {
		w.m = map[string]observability.ArchiveWait{}
	}
	if _, had := w.m[archiveWaitKey(tenant, id)]; !had && len(w.m) >= observability.MaxArchiveWaits {
		return
	}
	w.m[archiveWaitKey(tenant, id)] = observability.ArchiveWait{Tenant: tenant, ID: id, Code: code}
}

// keepRestoring drops every wait whose archive is not in the Restoring phase
// of the committed rows (it ended, was cancelled or is gone).
func (w *archiveWaits) keepRestoring(registry control.Volumes) {
	restoring := map[string]bool{}
	for _, j := range registry.Archives() {
		if j.Phase == "Restoring" {
			restoring[archiveWaitKey(j.Binding.Scope.Tenant, j.Binding.ID)] = true
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for k := range w.m {
		if !restoring[k] {
			delete(w.m, k)
		}
	}
}

// list is the waits in a fixed order.
func (w *archiveWaits) list() []observability.ArchiveWait {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []observability.ArchiveWait
	for _, v := range w.m {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b observability.ArchiveWait) int {
		return strings.Compare(archiveWaitKey(a.Tenant, a.ID), archiveWaitKey(b.Tenant, b.ID))
	})
	return out
}
