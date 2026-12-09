// SPDX-License-Identifier: Apache-2.0

// Package registryroute is the registry/forward:v1 Routable of the ingress
// tree (devel/design/ingress-mappable-slots.md "registry 자리"). A tree
// node that carries it hands every request below it to one managed
// registry's owner: blob transfers get the blob limits, the rest (tokens,
// manifests, listings) the small-request limits, and the owner is reached
// with TLS re-encryption to the registry's authority name.
//
// Compile is pure (the FSM runs it); where the owner is now comes from the
// node's Resolver, which sfcd fills from each committed view, so an owner
// move never rebuilds the ingress spec.
package registryroute

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/registry"
)

// Kind is registry/forward:v1.
var Kind = tree.KindRegistry

// Config is the node's Config: which registry (Tenant "" is the cluster's
// own) and, optionally, the limits. A nil group takes DefaultLimits.
type Config struct {
	Tenant     string               `json:",omitempty"`
	Registry   string               `json:"Registry"`
	Limits     *ingress.RouteLimits `json:",omitempty"`
	BlobLimits *ingress.RouteLimits `json:",omitempty"`
}

// The ingress caps: a route may not ask for more (internal/ingress).
const (
	maxTimeoutMS  = 24 * 60 * 60 * 1000
	minIdleMS     = 1000
	maxIdleMS     = 60 * 60 * 1000
	maxResponseMS = 10 * 60 * 1000
	// MaxBodyBytes is the largest request body a route may allow.
	MaxBodyBytes = 64 << 30
	maxRequests  = 1024
)

// ValidLimits reports whether l is inside the ingress caps. Requests 0 is
// unset (the listener's budget).
func ValidLimits(l ingress.RouteLimits) bool {
	return l.TimeoutMS >= 1 && l.TimeoutMS <= maxTimeoutMS && l.IdleMS >= minIdleMS && l.IdleMS <= maxIdleMS &&
		l.ResponseMS >= 1 && l.ResponseMS <= maxResponseMS && l.BodyBytes >= 1 && l.BodyBytes <= MaxBodyBytes &&
		l.Requests >= 0 && l.Requests <= maxRequests && l.IdleMS >= l.ResponseMS // ingress refuses idle < response (#1069)
}

// DefaultLimits are the starting values (Jay 2026-11-29 03:53–03:56 KST):
// app-route defaults for small requests, and for blob transfers 6h in all,
// 2 minutes with no byte moving, 60s for the response header and the
// registry's blob size (at most the ingress cap).
func DefaultLimits(blobBytes int64) (small, blob ingress.RouteLimits) {
	body := min(blobBytes, MaxBodyBytes)
	if body < 1 {
		body = MaxBodyBytes
	}
	return ingress.RouteLimits{TimeoutMS: 30000, IdleMS: 60000, ResponseMS: 10000, BodyBytes: 8 << 20},
		ingress.RouteLimits{TimeoutMS: 6 * 60 * 60 * 1000, IdleMS: 2 * 60 * 1000, ResponseMS: 60000, BodyBytes: body}
}

// Decode reads a node's Config. exact (the record names a tag) refuses
// unknown fields; otherwise they are ignored with a warning.
func Decode(raw json.RawMessage, exact bool) (Config, []string, error) {
	var c Config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var warnings []string
	if err := d.Decode(&c); err != nil {
		if !strings.Contains(err.Error(), "unknown field") {
			return Config{}, nil, &tree.Error{Code: tree.CodeInvalid, At: Kind.String(), Why: "config: " + err.Error()}
		}
		if exact {
			return Config{}, nil, &tree.Error{Code: tree.CodeConfigUnknown, At: Kind.String(), Why: err.Error()}
		}
		c = Config{}
		if err := json.Unmarshal(raw, &c); err != nil {
			return Config{}, nil, &tree.Error{Code: tree.CodeInvalid, At: Kind.String(), Why: "config: " + err.Error()}
		}
		warnings = append(warnings, Kind.String()+": "+err.Error()+": ignored")
	}
	if c.Tenant != "" && !lifecycle.ValidID(c.Tenant) || !lifecycle.ValidID(c.Registry) {
		return Config{}, nil, &tree.Error{Code: tree.CodeInvalid, At: Kind.String(), Why: "Tenant or Registry"}
	}
	for _, l := range []*ingress.RouteLimits{c.Limits, c.BlobLimits} {
		if l != nil && !ValidLimits(*l) {
			return Config{}, nil, &tree.Error{Code: tree.CodeInvalid, At: Kind.String(), Why: "limits outside the ingress caps"}
		}
	}
	return c, warnings, nil
}

// Backend is a registry's owner as this ingress node reaches it. Code set
// means no target: the request ends at once with that reason instead of
// waiting for a dial timeout.
type Backend struct {
	Address string
	Port    uint16
	// ServerName is the authority's host (the owner's certificate name).
	ServerName string
	// BlobBytes is the registry's blob size limit (the default blob body).
	BlobBytes int64
	Code      string
}

// The refusals of a registry node the tree change checks against the
// registry book (control).
const (
	// CodePlace: not at the authority's host, whole path and secured port.
	CodePlace tree.Code = "INGRESS_REGISTRY_PLACE"
	// CodeNoRegistry: no such registry in the node's scope.
	CodeNoRegistry tree.Code = "INGRESS_REGISTRY_UNKNOWN"
)

// The no-target reasons a Resolver gives.
const (
	CodeUnknown     = "REGISTRY_UNKNOWN"
	CodeStopped     = "REGISTRY_STOPPED"
	CodeUnreachable = "REGISTRY_INGRESS_UNREACHABLE"
)

// Resolver finds a registry's backend from the node's committed view.
type Resolver func(tenant, id string) Backend

var resolver atomic.Pointer[Resolver]

// SetResolver installs the node's resolver (sfcd at start).
func SetResolver(r Resolver) { resolver.Store(&r) }

func resolve(tenant, id string) Backend {
	if r := resolver.Load(); r != nil {
		return (*r)(tenant, id)
	}
	return Backend{Code: CodeUnknown}
}

// NoTarget is Handle's error when the registry cannot take the request
// now; ingress answers it as its own no-target failure.
type NoTarget struct{ Code string }

func (e *NoTarget) Error() string { return "registry route: no target: " + e.Code }

// ErrHasChildren refuses a registry node with children: it ends the tree.
var ErrHasChildren = errors.New("registry route has children")

type routable struct{}

func (routable) Kind() tree.Kind { return Kind }

func (routable) Compile(config json.RawMessage, children []tree.ChildRef, exact bool) (tree.Handler, []string, error) {
	if len(children) != 0 {
		return nil, nil, &tree.Error{Code: tree.CodeInvalid, At: Kind.String(), Why: ErrHasChildren.Error()}
	}
	c, warnings, err := Decode(config, exact)
	if err != nil {
		return nil, nil, err
	}
	return handler{c}, warnings, nil
}

type handler struct{ c Config }

// Handle picks the limit group by path and sends the request to the
// owner. Health checks need neither a token nor the authority's Host.
func (h handler) Handle(r *tree.Request) (tree.Action, error) {
	b := resolve(h.c.Tenant, h.c.Registry)
	if b.Code != "" {
		return nil, &NoTarget{Code: b.Code}
	}
	small, blob := DefaultLimits(b.BlobBytes)
	if h.c.Limits != nil {
		small = *h.c.Limits
	}
	if h.c.BlobLimits != nil {
		blob = *h.c.BlobLimits
	}
	limits := small
	path := r.Rest
	if r.HTTP != nil && r.HTTP.URL != nil {
		path = r.HTTP.URL.Path
	}
	if ingress.RegistryBlobPath(path) {
		limits = blob
	}
	raw, _ := json.Marshal(limits)
	return tree.ToBackend{Address: b.Address, Port: b.Port, TLS: &tree.BackendTLS{ServerName: b.ServerName}, Limits: raw}, nil
}

// HealthPath is the owner's health check (no token, no authority Host).
const HealthPath = registry.HealthPath

func init() { tree.Register(routable{}) }
