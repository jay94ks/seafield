//go:build linux

// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"context"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/nodestorage"
)

// DiskWait is a node-fixed volume whose disk is not as a running container
// needs it.
type DiskWait struct {
	Scope Scope
	// Source is what a container binds, besides the engine volume Name.
	Source, Name string
	// Back: the disk is there again, mounted anew; containers that started
	// before still hold the old mount.
	Back bool
}

const (
	diskLookWait  = 200 * time.Millisecond // what a report waits
	diskLookStuck = 10 * time.Second       // then a look that did not end counts as removed
)

type diskLook struct {
	done          chan struct{} // nil: no look outstanding
	since         time.Time
	removed, back bool
}

// diskLooks keeps at most one look at a volume's disk outstanding: a look at
// a dead disk can hang in the kernel and holds its thread until it returns.
type diskLooks struct {
	mu   sync.Mutex
	rows map[string]*diskLook
}

// get starts a look unless one is outstanding, waits for it until deadline
// and returns the last answer.
func (l *diskLooks) get(key string, deadline <-chan struct{}, look func() (removed, back bool)) (removed, back bool) {
	l.mu.Lock()
	if l.rows == nil {
		l.rows = map[string]*diskLook{}
	}
	row := l.rows[key]
	if row == nil {
		row = &diskLook{}
		l.rows[key] = row
	}
	if row.done == nil {
		done := make(chan struct{})
		row.done, row.since = done, time.Now()
		go func() {
			removed, back := look()
			l.mu.Lock()
			row.removed, row.back, row.done = removed, back, nil
			l.mu.Unlock()
			close(done)
		}()
	}
	done := row.done
	l.mu.Unlock()
	select {
	case <-done:
	case <-deadline:
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if row.done != nil && time.Since(row.since) > diskLookStuck {
		return true, false
	}
	return row.removed, row.back
}

// forget drops the rows of volumes that are gone.
func (l *diskLooks) forget(keep map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, row := range l.rows {
		if !keep[key] && row.done == nil {
			delete(l.rows, key)
		}
	}
}

// DiskWaits lists the applied volumes whose disk was taken out, or is back
// but not yet in use. It only reads, and takes no lock that a volume step
// holds.
func (m *FixedManager) DiskWaits(ctx context.Context) []DiskWait {
	ctx, cancel := context.WithTimeout(ctx, diskLookWait)
	defer cancel()
	var out []DiskWait
	keep := map[string]bool{}
	for _, key := range m.journal.Keys() {
		r, err := m.journal.Read(key)
		if err != nil || !r.State.Applied.Present || r.State.Desired.Resource != r.State.Applied {
			continue
		}
		c, err := m.original(key, r)
		if err != nil {
			continue
		}
		d, err := m.declaration(key, r.State.Applied)
		if err != nil {
			continue
		}
		keep[key] = true
		target, original, path := m.projector.sourcePath(d.Spec), c.Ready.Fixed.Directory, d.Selection.Path
		removed, back := m.looks.get(key, ctx.Done(), func() (bool, bool) { return lookAtDisk(path, target, original) })
		if removed || back {
			out = append(out, DiskWait{Scope: d.Spec.Scope, Source: target, Name: FixedNativeName(d.Spec.Scope), Back: !removed})
		}
	}
	m.looks.forget(keep)
	return out
}

// lookAtDisk reports that the registered directory is not there (removed),
// or that it is but the volume's own mount still shows the old one (back).
func lookAtDisk(path, target string, original nodestorage.Directory) (removed, back bool) {
	if !nodestorage.DiskThere(path, original) {
		return true, false
	}
	h, err := nodestorage.OpenDirectory(path)
	if err != nil {
		return true, false
	}
	defer h.Close()
	return false, staleProjection(target, h.Identity())
}
