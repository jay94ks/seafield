// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"net/http"
	"net/http/httptest"
)

// Fault is what happens to one API call.
type Fault int

const (
	// NoFault answers the call.
	NoFault Fault = iota
	// FailBefore answers an error without doing anything.
	FailBefore
	// LoseReply does the call and drops the connection instead of answering.
	LoseReply
)

// SetFault makes fn decide every API call from now on (nil: none). fn runs
// without the engine's lock, with the path without its version prefix.
func (e *Engine) SetFault(fn func(method, path string) Fault) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fault = fn
}

func (e *Engine) serveFault(h route, w http.ResponseWriter, r *http.Request, path string, args []string) {
	e.mu.Lock()
	decide := e.fault
	e.mu.Unlock()
	what := NoFault
	if decide != nil {
		what = decide(r.Method, path)
	}
	switch what {
	case FailBefore:
		writeError(w, http.StatusInternalServerError, "enginefake: injected failure")
	case LoseReply:
		h.fn(e, httptest.NewRecorder(), r, args)
		panic(http.ErrAbortHandler)
	default:
		h.fn(e, w, r, args)
	}
}

// RefuseCreate makes every create of a container whose environment fn accepts
// fail, as a container the engine cannot make does (nil: none).
func (e *Engine) RefuseCreate(fn func(env []string) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refuseCreate = fn
}

// HoldCreate runs fn before every create of a container and again once it is
// made, before the caller hears of it; fn may block. Returning true before the
// create drops it (nil: none).
func (e *Engine) HoldCreate(fn func(env []string, created bool) (drop bool)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.holdCreate = fn
}

// Label is one label of the container ref, "" without it.
func (e *Engine) Label(ref, name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.lookupContainer(ref); c != nil {
		return c.Config.Labels[name]
	}
	return ""
}
