// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"net/http"
	"sync"
)

// Routable is the extension point for code-driven mappables. Compile both
// checks a node's Config and children and builds its node-local handler:
// sfcd and the FSM call it only to check (the handler is dropped), each
// ingress node calls it again when building its spec. It must be
// deterministic: no network, clock or node-local state. exact is true when
// the record names a tag: unknown Config rules are then an error
// (INGRESS_ROUTABLE_CONFIG_UNKNOWN); following latest they come back as
// warnings and are ignored.
type Routable interface {
	Kind() Kind
	Compile(config json.RawMessage, children []ChildRef, exact bool) (h Handler, warnings []string, err error)
}

// ChildRef is one child of the node a Routable serves.
type ChildRef struct {
	ID   string
	Key  string
	Slot bool
}

// Request is what a Handler sees of a request.
type Request struct {
	HTTP *http.Request
	// Rest is the path left below the node.
	Rest string
	Port uint16
}

// Handler decides where a request that reached its node goes.
type Handler interface {
	Handle(r *Request) (Action, error)
}

// Action is run by ingress; ToChild and ToBackend are given, a custom
// implementation returns its own.
type Action interface {
	Execute(x Exchange) error
}

// Exchange is ingress's side of running an action (implemented by the
// ingress runtime).
type Exchange interface {
	Descend(child string) error
	Backend(b ToBackend) error
	Writer() http.ResponseWriter
	Request() *http.Request
}

// ToChild descends into one child of the node.
type ToChild struct{ ID string }

func (a ToChild) Execute(x Exchange) error { return x.Descend(a.ID) }

// ToBackend sends the request to a backend the way a load-balancing slot's
// backend runs (TLS, limits, error rules).
type ToBackend struct {
	Address string
	Port    uint16
	TLS     *BackendTLS     `json:",omitempty"`
	Limits  json.RawMessage `json:",omitempty"`
	// ForwardedFor adds X-Forwarded-For.
	ForwardedFor bool `json:",omitempty"`
	// KeepPath sends the request's whole path; otherwise the path left
	// below the node (Request.Rest).
	KeepPath bool `json:",omitempty"`
}

func (a ToBackend) Execute(x Exchange) error { return x.Backend(a) }

// BackendTLS re-encrypts to the backend and checks its name.
type BackendTLS struct {
	ServerName string
}

var (
	registryMu sync.RWMutex
	registry   = map[Kind]Routable{}
)

// Register adds an implementation at its exact kind; a second registration
// of the same kind panics (at start, like a duplicate flag).
func Register(r Routable) {
	k := r.Kind()
	if !k.Exact() {
		panic("tree: Routable registered without a tag: " + k.String())
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[k]; dup {
		panic("tree: Routable registered twice: " + k.String())
	}
	registry[k] = r
}

// Lookup is the implementation of exact kind k.
func Lookup(k Kind) (Routable, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	r, ok := registry[k]
	return r, ok
}

// Known is every registered kind (the node's feature list draws from it).
func Known() []Kind {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]Kind, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	return out
}

// Latest is the highest tag of family both registered here and in known
// (the cluster-wide feature intersection the writer passes; nil means
// everything registered here).
func Latest(family string, known func(Kind) bool) (Kind, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	var best Kind
	for k := range registry {
		if k.Family() == family && k.Tag > best.Tag && (known == nil || Baseline(k) || known(k)) {
			best = k
		}
	}
	return best, best.Tag != 0
}
