// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/registry"
)

// SetRegistryIngressAction maps a managed registry's authority host on one
// node's ingress gateway, or removes the mapping (Jay 2026-11-29 03:49 KST:
// set only from the web; devel/design/registry-ingress.md). It is a field
// of the registry entry, not of its Specification, so changing it never
// restarts the registry or changes its run.
const SetRegistryIngressAction = "set-registry-ingress"

// RegistryRouteLimits is one group of per-route ingress limits. The names
// match ingress.RouteLimits and app.yaml x-sfc.ingress[].limits (yaml-formats.md
// 3.1): request timeout, idle time (any byte either way resets it), response
// header wait, request body size and concurrent requests. All are set except
// Requests, where 0 is unset: the default (64) lowered to the tenant's ingress
// limit on the node. A Requests the operator wrote above that limit is
// refused (INGRESS_LIMIT_EXCEEDED), as for app routes.
type RegistryRouteLimits struct {
	TimeoutMS, IdleMS, ResponseMS, BodyBytes int64
	Requests                                 int
}

// The ingress caps (internal/ingress): a route may not ask for more.
const (
	maxRouteTimeoutMS  = 24 * 60 * 60 * 1000
	minRouteIdleMS     = 1000
	maxRouteIdleMS     = 60 * 60 * 1000
	maxRouteResponseMS = 10 * 60 * 1000
	maxRouteBodyBytes  = 64 << 30
	maxRouteRequests   = 1024
)

func (l RegistryRouteLimits) valid() bool {
	return l.TimeoutMS >= 1 && l.TimeoutMS <= maxRouteTimeoutMS && l.IdleMS >= minRouteIdleMS && l.IdleMS <= maxRouteIdleMS && l.ResponseMS >= 1 && l.ResponseMS <= maxRouteResponseMS && l.BodyBytes >= 1 && l.BodyBytes <= maxRouteBodyBytes && l.Requests >= 0 && l.Requests <= maxRouteRequests && l.IdleMS >= l.ResponseMS // ingress refuses idle < response (#1069)
}

// RegistryIngress is where a registry is mapped. The host is the
// authority's host and the path is all of it; Limits apply to tokens,
// manifests and listings, BlobLimits to blob uploads and downloads
// (/v2/<name>/blobs/uploads/…, /v2/<name>/blobs/<digest>).
type RegistryIngress struct {
	Node, Gateway      string
	Limits, BlobLimits RegistryRouteLimits
}

func (i RegistryIngress) valid() bool {
	return lifecycle.ValidID(i.Node) && (i.Gateway == "external" || i.Gateway == "local") && i.Limits.valid() && i.BlobLimits.valid()
}

// The reasons a mapped node could not open a registry's route.
const (
	RegistryIngressUnreachable = "REGISTRY_INGRESS_UNREACHABLE"
	RegistryIngressTLSRequired = "REGISTRY_INGRESS_TLS_REQUIRED"
)

// RegistryIngressProblem is the mapped node's report that it could not open
// the route of mapping IngressRevision (web UI-80I). A report for another
// revision or node is refused; the node clears it once the route opens.
type RegistryIngressProblem struct {
	Node, Code      string
	IngressRevision uint64
	At              int64
}

func (q RegistryIngressProblem) valid(at int64) bool {
	return lifecycle.ValidID(q.Node) && q.IngressRevision > 0 && q.At == at && (q.Code == "" || q.Code == RegistryIngressUnreachable || q.Code == RegistryIngressTLSRequired)
}

// reduceRegistryIngressReport records ("ingress-problem") or clears
// ("ingress-ok") the mapped node's problem.
func (p Policy) reduceRegistryIngressReport(s state.State, entry RegistryEntry, r RegistryReport) (RegistryEntry, state.Code) {
	q := *r.IngressProblem
	if entry.Deleted || entry.Ingress == nil || q.IngressRevision != entry.IngressRevision || q.Node != entry.Ingress.Node {
		return entry, state.ConditionFailed
	}
	if owner, err := p.nodeOwner(s, q.Node); err != nil || owner != r.Reporter {
		return entry, state.Forbidden
	}
	if r.Action == "ingress-ok" {
		if entry.IngressProblem == nil {
			return entry, state.ConditionFailed
		}
		entry.IngressProblem = nil
		return entry, state.Applied
	}
	if old := entry.IngressProblem; old != nil && (old.Code == q.Code || old.At > q.At) {
		return entry, state.ConditionFailed
	}
	entry.IngressProblem = &q
	return entry, state.Applied
}

// RegistryIngressSet sets (Ingress non-nil) or clears (nil) a mapping.
// Expected is the entry's IngressRevision.
type RegistryIngressSet struct {
	Tenant, ID string
	Ingress    *RegistryIngress
}

// DefaultRegistryIngress is the web card's starting values (Jay 2026-11-29
// 03:53–03:56 KST): app-route defaults for small requests, and for blob
// transfers 6h in all, 2 minutes with no byte moving, 60s for the response
// header and the registry's blob size (at most the ingress cap).
func DefaultRegistryIngress(spec registry.Specification, node, gateway string) RegistryIngress {
	body := min(spec.Blobs.BlobBytes, maxRouteBodyBytes)
	if body < 1 {
		body = maxRouteBodyBytes
	}
	return RegistryIngress{Node: node, Gateway: gateway,
		Limits:     RegistryRouteLimits{TimeoutMS: 30000, IdleMS: 60000, ResponseMS: 10000, BodyBytes: 8 << 20},
		BlobLimits: RegistryRouteLimits{TimeoutMS: 6 * 60 * 60 * 1000, IdleMS: 2 * 60 * 1000, ResponseMS: 60000, BodyBytes: body},
	}
}

// reduceRegistryIngress applies a set-registry-ingress change to entry. The
// registry's Revision, Spec and run stay as they are.
func (p Policy) reduceRegistryIngress(s state.State, entry RegistryEntry, set RegistryIngressSet, expected uint64) (RegistryEntry, state.Code) {
	if entry.Deleted || entry.IngressRevision != expected || entry.IngressRevision == ^uint64(0) {
		return entry, state.ConditionFailed
	}
	if set.Ingress != nil {
		// A cluster built-in registry has no workspace ingress quota to
		// charge; its ingress mapping is not offered yet.
		if entry.Spec.Tenant == "" {
			return entry, state.Forbidden
		}
		if !set.Ingress.valid() {
			return entry, state.Invalid
		}
		if _, err := p.nodeOwner(s, set.Ingress.Node); err != nil {
			return entry, state.ConditionFailed
		}
		limit, err := p.TenantIngressRuntime(s, entry.Spec.Tenant, set.Ingress.Node)
		if err != nil {
			return entry, state.Forbidden
		}
		if set.Ingress.Limits.Requests > limit.MaxRequests || set.Ingress.BlobLimits.Requests > limit.MaxRequests {
			return entry, state.IngressLimitExceeded
		}
		if entry.Ingress != nil && *entry.Ingress == *set.Ingress {
			return entry, state.ConditionFailed
		}
	} else if entry.Ingress == nil {
		return entry, state.ConditionFailed
	}
	entry.Ingress = set.Ingress
	entry.IngressProblem = nil // about the mapping it replaces
	entry.IngressRevision++
	return entry, state.Applied
}

// TenantIngressRuntime is the listener-wide limit set of tenant's ingress on
// node: the ingress default lowered to the tenant's and the node's ingress
// quota there, as an app route's unset limits are (resource_view.go). It
// needs no actor: the serving node and the reducer both read it.
func (p Policy) TenantIngressRuntime(s state.State, tenant, node string) (deployment.IngressRuntime, error) {
	r, err := p.Resources(s)
	if err != nil {
		return deployment.IngressRuntime{}, err
	}
	global, ok := r.Quotas.Limit("", node)
	scoped, grant := r.Quotas.Limit(tenant, node)
	if !ok || !grant {
		return deployment.IngressRuntime{}, access.ErrDenied
	}
	return deployment.LowerIngressRuntime(deployment.DefaultIngressRuntime, min(scoped.MaxIngressRequests, global.MaxIngressRequests), min(scoped.MaxIngressConnections, global.MaxIngressConnections), min(scoped.IngressBufferBytes, global.IngressBufferBytes)), nil
}

// The reasons a registry's owner could not start a run.
const (
	// RegistryDataForeign: the Volume holds another registry's or another
	// cluster's registry data (kept from before a re-initialization, or a
	// directory registered over another registry).
	RegistryDataForeign = "REGISTRY_DATA_FOREIGN"
	// RegistryDataDamaged: the registry data is incomplete or inconsistent.
	RegistryDataDamaged = "REGISTRY_DATA_DAMAGED"
	// RegistryStartFailed: anything else (certificate, port, Volume access).
	RegistryStartFailed = "REGISTRY_START_FAILED"
)

// RegistryStartProblem is the owner's report that it could not start the
// active run; a report repeats only when the code changes.
type RegistryStartProblem struct {
	Code string
	At   int64
}

func (q RegistryStartProblem) valid(at int64) bool {
	return q.At == at && (q.Code == RegistryDataForeign || q.Code == RegistryDataDamaged || q.Code == RegistryStartFailed)
}
