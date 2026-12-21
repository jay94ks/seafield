// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
)

// adoptedVolumes answers NativeManager's "is this key an adopted volume" from
// this node's own committed state. The answer is rebuilt only when the volumes
// book moved. A read that fails keeps the last answer (adoptions are only
// added, so the last one is never wrong about a volume it names) and says why
// once; before any read there is none.
type adoptedVolumes struct {
	mu       sync.Mutex
	revision uint64
	known    bool
	natives  map[string]control.AdoptedNative
}

// adoptedNative is the lookup given to NativeManager.SetAdopted.
func (r *Runtime) adoptedNative(key string) (engine.AdoptedVolume, bool) {
	a := &r.adopted
	a.mu.Lock()
	defer a.mu.Unlock()
	view, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		logsub.Changed(logsub.Volume, "adopted-volumes/read", "adopted volumes: this node's committed state cannot be read (%v); the last answer is used", err)
		return a.lookup(key)
	}
	if revision := view.State.Object(control.VolumesKey).Revision; !a.known || revision != a.revision {
		natives, err := r.controlPolicy.AdoptedNatives(view.State)
		if err != nil {
			logsub.Changed(logsub.Volume, "adopted-volumes/read", "adopted volumes: the volumes book is unreadable (%v); the last answer is used", err)
			return a.lookup(key)
		}
		a.revision, a.known, a.natives = revision, true, natives
	}
	logsub.ClearChanged(logsub.Volume, "adopted-volumes/read")
	return a.lookup(key)
}

func (a *adoptedVolumes) lookup(key string) (engine.AdoptedVolume, bool) {
	n, ok := a.natives[key]
	if !ok {
		return engine.AdoptedVolume{}, false
	}
	return engine.AdoptedVolume{Native: n.Native, Owner: n.Owner}, true
}
