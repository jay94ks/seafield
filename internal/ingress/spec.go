// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"github.com/jay94ks/seafield/internal/schema"
	"net/netip"
)

// Certificate is an installation-local reference; private bytes never enter
// Shared Desired or the ingress journal.
type Certificate struct{ CertFile, KeyFile string }
type Listener struct {
	ID      string `yaml:"id"`
	Address string `yaml:"address,omitempty"`
	// TLS serves HTTPS with the store certificate linked to each SNI host.
	TLS    bool   `json:",omitempty" yaml:"tls,omitempty"`
	Shared string `json:",omitempty" yaml:"shared,omitempty"`
	HTTP3  bool   `yaml:"http3,omitempty"`
}
type BackendSpec struct {
	Revision            uint64 `json:",omitempty"`
	Draining, Suspended bool   `json:",omitempty"`
	ID, Task, Network   string
	Node, Version       string            `json:",omitempty"`
	Labels              map[string]string `json:",omitempty"`
	Generation          uint64
	Address             netip.Addr
	Port                uint16
	Weight, Capacity    int
	HealthPath          string
	// TLS, when set, makes ingress connect over TLS (see BackendTLS).
	TLS *BackendTLS `json:",omitempty"`
	// Grant, when set, makes this a granted backend: it has no address on
	// this node and no network dependency; each connection is a stream the
	// task's node opens after checking the placement (SFCP IngressConnect).
	Grant *BackendGrant `json:",omitempty"`
	// Action is the action that minted this task generation (the pair
	// (action, Generation) Raft records for it): the owner's report carries
	// it and the gateway takes the report only when it names the action Raft
	// records for the generation. Nil when the claim has none.
	Action *ActionRef `json:",omitempty"`
}

// ActionRef is an action id: the first 16 bytes of the digest of the
// intent's actor and request (control.ActionID).
type ActionRef [16]byte

// BackendGrant names the task's node and what the grant request carries.
type BackendGrant struct {
	// Owner is the hex key of the node that runs the task.
	Owner string
	// Key is the ingress key and Service the service the backend belongs to,
	// as the owner knows them.
	Key, Service string
}
type Service struct {
	ID       string
	Backends []BackendSpec
	Balance  *Balance `json:",omitempty"`
	// Source is the app service and port this Service was resolved from
	// (tree targets find their Service by it).
	Source *ServiceSource `json:",omitempty"`
}

// Spec is one app's backend pool on this node. Listeners and Routes are no
// longer read: the ingress tree routes every request (tree_router.go), and
// the gateways own the sockets. They stay only until the cluster-app route
// file and the ingress management book drop them (R2).
type Spec struct {
	DynamicBackends bool   `json:",omitempty"`
	BindingRevision uint64 `json:",omitempty"`
	// ServiceSet says the service list is not part of the native's identity:
	// a service may join or leave while the listener keeps serving the others
	// (feature app-ingress-service-set). It needs DynamicBackends.
	ServiceSet bool `json:",omitempty"`
	// Continues names the native ID of the original this spec carries on: the
	// ID the listener was admitted under, before the service list became a
	// moving part. Empty for a listener that started with ServiceSet. The
	// control reducer checks it against the applied claim, the manager against
	// the kept record.
	Continues      string `json:",omitempty"`
	Schema         uint8
	Owner          string
	Tenant, App    string `json:",omitempty"`
	SystemWildcard bool   `json:",omitempty"`
	// ViaGrant marks the spec of an ingress-only gateway node's own goal
	// (app-gateway-backend-grant): the committed spec still carries no grant,
	// but the instance this node keeps for it serves from granted backends,
	// so it is decoded like a local instance (decodeFor).
	ViaGrant                                                                   bool `json:",omitempty"`
	Listeners                                                                  []Listener
	Routes                                                                     []Route
	Services                                                                   []Service
	MaxRequests, MaxConnections, MaxHeaderBytes, BufferBytes                   int
	MaxBodyBytes                                                               int64
	RequestTimeoutMS, DialTimeoutMS, ResponseHeaderTimeoutMS, HealthIntervalMS int
	Lifecycle                                                                  schema.Lifecycle
}

// LocalInstancePrefix starts the key of an instance that exists only on its
// node and is never committed (a gateway's grant instance). Only such an
// instance may carry a granted backend.
const LocalInstancePrefix = "grant/"

// DecodeSpec decodes a spec that came from the committed cluster state. It
// refuses a granted backend: a committed spec must never make an owner dial
// a grant, and the verdict on committed specs does not change.
func DecodeSpec(value string) (Spec, error) { return decodeSpec(value, false) }

// DecodeLocalSpec decodes a node-local spec, which may carry granted
// backends. Use it only for instances whose key starts with LocalInstancePrefix.
func DecodeLocalSpec(value string) (Spec, error) { return decodeSpec(value, true) }

func decodeSpec(value string, local bool) (Spec, error) {
	s, err := schema.Decode[Spec]([]byte(value))
	if err != nil || s.Schema != 1 || s.Owner == "" || !s.Lifecycle.Valid() || len(s.Listeners) > 64 || len(s.Routes) > 256 || len(s.Services) == 0 || len(s.Services) > 128 || ValidateLimits(s) != nil {
		return s, ErrRoute
	}
	if s.DynamicBackends != (s.BindingRevision != 0) || s.ServiceSet && !s.DynamicBackends || s.Continues != "" && (!s.ServiceSet || !validNativeID(s.Continues)) {
		return s, ErrRoute
	}
	// Listeners and Routes are unread (the tree routes, shared gateways
	// listen): a stale goal row may name anything and fails nothing.
	services := map[string]bool{}
	backendIDs := map[string]bool{}
	backends := 0
	for _, v := range s.Services {
		generations := map[string][]BackendSpec{}
		if v.ID == "" || services[v.ID] || len(v.Backends) == 0 && !s.DynamicBackends || len(v.Backends) > 128 {
			return s, ErrRoute
		}
		services[v.ID] = true
		if v.Balance != nil && v.Balance.Validate() != nil {
			return s, ErrRoute
		}
		for _, b := range v.Backends {
			if b.Grant != nil && !local {
				return s, ErrRoute
			}
			if len(b.Labels) > 64 {
				return s, ErrRoute
			}
			for key, value := range b.Labels {
				if key == "" || len(key) > 128 || len(value) > 1024 {
					return s, ErrRoute
				}
			}
			if s.DynamicBackends && b.Revision < b.Generation || !s.DynamicBackends && (b.Revision != 0 || b.Draining || b.Suspended) {
				return s, ErrRoute
			}
			if b.ID == "" || len(b.ID) > 128 || backendIDs[b.ID] && !successor(s, generations[b.ID], b) || b.Task == "" || b.Network == "" || b.Generation == 0 || !validBackendAddress(b) || b.Port == 0 || b.Weight < 1 || b.Weight > 1024 || b.Capacity < 1 || b.Capacity > s.MaxRequests || !validPath(b.HealthPath) || b.TLS != nil && !validBackendServer(b.TLS.ServerName) {
				return s, ErrRoute
			}
			backendIDs[b.ID] = true
			generations[b.ID] = append(generations[b.ID], b)
			backends++
		}
	}
	if backends > 1024 {
		return s, ErrRoute
	}
	return s, nil
}

// ValidateLimits shares the real server budgets with declaration validation.
func ValidateLimits(s Spec) error {
	if s.MaxRequests < 1 || s.MaxRequests > 1024 || s.MaxConnections < 1 || s.MaxConnections > 4096 || s.MaxHeaderBytes < 1024 || s.MaxHeaderBytes > 64<<10 || s.MaxBodyBytes < 1 || s.MaxBodyBytes > 64<<20 || s.BufferBytes < s.MaxRequests*(64<<10) || s.BufferBytes > 64<<20 || s.DialTimeoutMS < 1 || s.DialTimeoutMS > 30000 || s.ResponseHeaderTimeoutMS < 1 || s.ResponseHeaderTimeoutMS > 60000 || s.RequestTimeoutMS < 1 || s.RequestTimeoutMS > 3600000 || s.HealthIntervalMS < 50 || s.HealthIntervalMS > 60000 {
		return ErrRoute
	}
	return nil
}

// successor says whether b may share its ID with the one generation already
// listed in the same service: a same-node surge keeps the older generation of
// the same Task draining beside its successor until its requests settle.
func successor(s Spec, listed []BackendSpec, b BackendSpec) bool {
	if !s.DynamicBackends || len(listed) != 1 {
		return false
	}
	other := listed[0]
	older := min(other.Generation, b.Generation)
	return other.Task == b.Task && other.Generation != b.Generation && (other.Generation == older && other.Draining || b.Generation == older && b.Draining)
}

// validBackendAddress checks where a backend is: a real address, or none for
// a granted backend (which names its owner instead).
func validBackendAddress(b BackendSpec) bool {
	if b.Grant != nil {
		return !b.Address.IsValid() && len(b.Grant.Owner) == 64 && b.Grant.Key != "" && len(b.Grant.Key) <= 512 && b.Grant.Service != "" && len(b.Grant.Service) <= 128
	}
	return b.Address.IsValid() && !b.Address.Is4In6() && b.Address.Zone() == "" && !b.Address.IsUnspecified() && !b.Address.IsMulticast()
}
