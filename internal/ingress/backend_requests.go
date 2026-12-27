// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"strings"
	"time"
)

// MaxBackendAsks bounds one question about the requests on backends.
const MaxBackendAsks = 256

// BackendAsk names one backend as its owner knows it.
type BackendAsk struct {
	Key, Service, Task string
	Generation         uint64
}

// BackendLoad is what a gateway still carries on a backend.
type BackendLoad struct {
	BackendAsk
	// Carried: a listener here has the backend's ingress.
	Carried bool
	// Applied: no listener gives the backend a new request.
	Applied bool
	// Requests are the ordinary requests on it, Realtime the connections
	// that have no end of their own.
	Requests, Realtime int
	// Another: every listener that carries the service has a healthy
	// backend of it that is not the asking server's.
	Another bool
}

// LeaveLimits are how long an ordinary request may stay on a leaving
// backend: while another one serves, and when nothing takes over.
func LeaveLimits() (another, last time.Duration) { return leaveLongest, stopLongest }

// BackendLoad answers for each asked backend, from the instance of its key
// and from the ones this gateway serves through a backend grant
// (grant/<key>#...). own reports whether a task is the asking server's.
func (m *Manager) BackendLoad(asks []BackendAsk, own func(task string) bool) []BackendLoad {
	out := make([]BackendLoad, 0, len(asks))
	for _, a := range asks {
		var carrying []*instance
		m.mu.Lock()
		for key, i := range m.instances {
			if key == a.Key || strings.HasPrefix(key, LocalInstancePrefix+a.Key+"#") {
				carrying = append(carrying, i)
			}
		}
		m.mu.Unlock()
		load := BackendLoad{BackendAsk: a, Applied: true}
		another := true
		for _, i := range carrying {
			i.mu.Lock()
			one := i.backendLoad(a, own)
			i.mu.Unlock()
			if !one.Carried {
				continue
			}
			load.Carried = true
			load.Applied = load.Applied && one.Applied
			load.Requests += one.Requests
			load.Realtime += one.Realtime
			another = another && one.Another
		}
		load.Another = load.Carried && another
		out = append(out, load)
	}
	return out
}

// backendLoad is BackendLoad for one backend of one instance. Caller holds
// i.mu.
func (i *instance) backendLoad(a BackendAsk, own func(task string) bool) BackendLoad {
	load := BackendLoad{BackendAsk: a, Applied: true}
	type backend struct {
		id         string
		generation uint64
	}
	healthy := map[backend]bool{}
	for _, j := range i.record.Balances {
		for _, b := range j.Backends {
			if b.Spec.Healthy && !b.Spec.Draining {
				healthy[backend{b.Spec.ID, b.Spec.Generation}] = true
			}
		}
	}
	ids := map[string]bool{}
	for _, s := range i.record.Spec.Services {
		if s.ID != a.Service {
			continue
		}
		load.Carried = true
		for _, b := range s.Backends {
			switch {
			case b.Task == a.Task && b.Generation == a.Generation:
				ids[b.ID] = true
				load.Applied = load.Applied && b.Suspended
			case !b.Suspended && !b.Draining && !own(b.Task) && healthy[backend{b.ID, b.Generation}]:
				load.Another = true
			}
		}
	}
	for _, flow := range i.flows {
		if flow.at.service != a.Service || flow.at.generation != a.Generation || !ids[flow.at.backend] {
			continue
		}
		if flow.realtime {
			load.Realtime++
		} else {
			load.Requests++
		}
	}
	return load
}
