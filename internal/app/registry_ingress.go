// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// registryIngressPrefix keys a registry's ingress mapping in the ingress
// manager (control.RegistryEntry.Ingress; devel/design/registry-ingress.md).
// Like cluster app routes, these keys come from their own record, so the
// app ingress loops leave them alone.
const registryIngressPrefix = "registry-ingress/"

// registryIngressTask marks a registry backend: it is the owner's sfcd, not
// a Task, and needs no network of its own on the owner itself.
const registryIngressTask = "registry/"

// registryHealthPath answers 200 without a token or the authority's Host.
const registryHealthPath = registry.HealthPath

func registryIngressKey(key string) bool { return strings.HasPrefix(key, registryIngressPrefix) }

// ingressOwnedElsewhere is an ingress key another loop than the app
// projection's serves.
func ingressOwnedElsewhere(key string) bool {
	return clusterAppIngressKey(key) || registryIngressKey(key)
}

// reconcileRegistryIngress serves each registry mapping on the node it
// names. One IngressRevision is one ingress generation: a changed or removed
// mapping drains the old listeners first. The backend follows the owner
// (dynamic backends bound to the registry's Revision), so moving nothing
// else restarts the listeners.
func (r *Runtime) reconcileRegistryIngress(ctx context.Context, v cluster.View) error {
	if r.ingress == nil || r.installation == nil {
		return nil
	}
	book, err := r.controlPolicy.Registries(v.State)
	if err != nil {
		return err
	}
	management, err := r.controlPolicy.IngressManagement(v.State)
	if err != nil {
		return err
	}
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	self := r.installation.record.Root.Self.ID
	wanted := map[string]bool{}
	var failed error
	for _, entry := range book.Entries() {
		if entry.Ingress == nil && entry.IngressRevision == 0 {
			continue
		}
		key := registryIngressPrefix + entry.Spec.Tenant + "/" + entry.Spec.ID
		wanted[key] = true
		on := !entry.Deleted && entry.Ingress != nil && entry.Ingress.Node == self
		var spec ingress.Spec
		mapped, problem, known := on, "", on
		if on {
			gateways, _ := management.NodeGateways(self)
			limits, lerr := r.registryIngressLimits(v, entry.Spec.Tenant, self)
			if lerr != nil {
				failed = errors.Join(failed, lerr)
				on, known = false, false
			} else if spec, err = registryIngressSpec(r.owner, entry, gateways.Configuration, limits, r.registryIngressBackend(entry.Spec, self, resources.Networks)); err != nil {
				failed = errors.Join(failed, fmt.Errorf("registry %s/%s ingress on %s: %w", entry.Spec.Tenant, entry.Spec.ID, self, err))
				on = false
				problem, known = registryIngressProblemCode(err)
			}
		}
		rerr := r.reconcileRegistryIngressKey(ctx, key, entry.IngressRevision, on, spec)
		failed = errors.Join(failed, rerr)
		// The route opened (or cannot open for a reason the mapping can fix):
		// tell the web so the card can say why.
		if mapped && known && (problem != "" || rerr == nil) {
			failed = errors.Join(failed, r.reportRegistryIngressProblem(ctx, v, entry, self, problem))
		}
	}
	// A registry that vanished from the book entirely leaves its listeners
	// to drain.
	for _, key := range r.ingress.Keys() {
		if registryIngressKey(key) && !wanted[key] {
			failed = errors.Join(failed, r.reconcileRegistryIngressKey(ctx, key, 0, false, ingress.Spec{}))
		}
	}
	return failed
}

func (r *Runtime) reconcileRegistryIngressKey(ctx context.Context, key string, generation uint64, on bool, spec ingress.Spec) error {
	old, err := r.ingress.Observe(key)
	exists := err == nil
	if exists && !old.Gone && (!on || old.Generation != generation) {
		if old.Draining {
			return nil // Gone once its requests end
		}
		current, _, found := r.ingress.NativeSource(key, old.Generation)
		if !found {
			return ingress.ErrRoute
		}
		current.Lifecycle = schema.Lifecycle{Drain: true, Nonce: registryIngressDrainNonce(key, old.Generation)}
		return r.ingress.Reconcile(ctx, key, old.Revision+1, old.Generation, &current)
	}
	if !on || exists && old.Generation > generation {
		return nil
	}
	if exists && old.Gone && old.Generation == generation {
		return nil // this generation was served and drained already
	}
	revision := max(generation, old.Revision)
	if exists && old.Gone {
		revision = max(generation, old.Revision+1)
	}
	return r.ingress.Reconcile(ctx, key, revision, generation, &spec)
}

func registryIngressDrainNonce(key string, generation uint64) (nonce [16]byte) {
	sum := sha256.Sum256([]byte("sfc-registry-ingress-drain\x00" + key + "\x00" + strconv.FormatUint(generation, 10)))
	copy(nonce[:], sum[:])
	return nonce
}

// registryIngressLimits is the listener-wide limit set: the file default,
// lowered to the tenant's ingress limit on this node.
func (r *Runtime) registryIngressLimits(v cluster.View, tenant, node string) (deployment.IngressRuntime, error) {
	return r.controlPolicy.TenantIngressRuntime(v.State, tenant, node)
}

// registryBackend is where ingress on node reaches the registry's owner:
// loopback on the owner itself, else the owner's fixed server address over
// sfc-system. A registry listening on one other address (a LAN IP) cannot
// be reached from another node.
type registryBackend struct {
	addr  netip.Addr
	port  uint16
	known bool
}

func (r *Runtime) registryIngressBackend(spec registry.Specification, node string, networks tenancy.Networks) registryBackend {
	listen, err := netip.ParseAddrPort(spec.Address)
	if err != nil {
		return registryBackend{}
	}
	if spec.Node == node {
		addr := listen.Addr()
		if addr.IsUnspecified() {
			addr = netip.MustParseAddr("127.0.0.1")
			if listen.Addr().Is6() {
				addr = netip.IPv6Loopback()
			}
		}
		return registryBackend{addr, listen.Port(), true}
	}
	server, ok := networks.NodeAddress(spec.Node)
	if !ok || !listen.Addr().IsUnspecified() && listen.Addr() != server {
		return registryBackend{}
	}
	return registryBackend{server, listen.Port(), true}
}

var errRegistryIngressUnreachable = errors.New("REGISTRY_INGRESS_UNREACHABLE: the registry listens on one address the ingress node cannot reach; listen on every address or the owner's server address")
var errRegistryIngressTLS = errors.New("REGISTRY_INGRESS_TLS_REQUIRED: the gateway has no TLS listener on the authority's port")

// registryIngressProblemCode is the reported code of a spec error; known is
// false for an error the mapping cannot fix, which is only logged.
func registryIngressProblemCode(err error) (code string, known bool) {
	switch {
	case errors.Is(err, errRegistryIngressUnreachable):
		return control.RegistryIngressUnreachable, true
	case errors.Is(err, errRegistryIngressTLS):
		return control.RegistryIngressTLSRequired, true
	}
	return "", false
}

// reportRegistryIngressProblem records code ("" clears) on the entry when it
// differs from what the entry already says about this mapping.
func (r *Runtime) reportRegistryIngressProblem(ctx context.Context, v cluster.View, entry control.RegistryEntry, self, code string) error {
	if old := entry.IngressProblem; old == nil && code == "" || old != nil && old.Code == code {
		return nil
	}
	action := "ingress-problem"
	if code == "" {
		action = "ingress-ok"
	}
	at := time.Now().Unix()
	report := control.RegistryReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Tenant: entry.Spec.Tenant, ID: entry.Spec.ID, Action: action,
		Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.RegistriesKey).Revision, Index: v.State.Index(), At: at,
		IngressProblem: &control.RegistryIngressProblem{Node: self, Code: code, IngressRevision: entry.IngressRevision, At: at}}
	report.Signature = r.sign(control.RegistryReportBytes(report))
	raw, _ := json.Marshal(report)
	reply, err := r.appCall(ctx, "registry-report", raw)
	if err != nil {
		return fmt.Errorf("registry %s/%s ingress %s report: %w", entry.Spec.Tenant, entry.Spec.ID, action, err)
	}
	if reply.Committed == nil || reply.Committed.Result.Code != state.Applied {
		logsub.Warnf(logsub.Registry, "registry %s/%s: ingress %s report not applied (committed %v)", entry.Spec.Tenant, entry.Spec.ID, action, reply.Committed != nil)
	}
	return nil
}

// registryIngressSpec is the ingress spec of one registry mapping: the
// authority host, every path, the gateway's TLS listeners on the authority's
// port, and one TLS backend that is the registry's owner.
func registryIngressSpec(owner string, entry control.RegistryEntry, gateways ingress.GatewayConfiguration, limits deployment.IngressRuntime, backend registryBackend) (ingress.Spec, error) {
	m := *entry.Ingress
	if !backend.known {
		return ingress.Spec{}, errRegistryIngressUnreachable
	}
	u, err := url.Parse("https://" + entry.Spec.Authority)
	if err != nil {
		return ingress.Spec{}, err
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = "443"
	}
	gateway := gateways.External
	if m.Gateway == "local" {
		gateway = gateways.Local
	}
	s := ingress.Spec{Schema: 1, Owner: owner, Tenant: entry.Spec.Tenant, App: registryIngressTask + entry.Spec.ID, DynamicBackends: true, BindingRevision: entry.Revision,
		MaxRequests: limits.MaxRequests, MaxConnections: limits.MaxConnections, MaxHeaderBytes: limits.MaxHeaderBytes, MaxBodyBytes: limits.MaxBodyBytes, BufferBytes: limits.BufferBytes,
		RequestTimeoutMS: limits.RequestTimeoutMS, DialTimeoutMS: limits.DialTimeoutMS, ResponseHeaderTimeoutMS: limits.ResponseHeaderTimeoutMS, HealthIntervalMS: limits.HealthIntervalMS}
	if gateway.Enabled {
		for _, l := range gateway.Listeners {
			if a, err := netip.ParseAddrPort(l.Address); l.TLS && err == nil && strconv.Itoa(int(a.Port())) == port {
				s.Listeners = append(s.Listeners, ingress.Listener{ID: "listener-" + strconv.Itoa(len(s.Listeners)+1), Shared: l.ID})
			}
		}
	}
	if len(s.Listeners) == 0 {
		return ingress.Spec{}, errRegistryIngressTLS
	}
	// An unset Requests takes the listener's request budget; a set one above
	// it (the tenant's limit was lowered after the mapping) is lowered to it.
	route := func(l control.RegistryRouteLimits) *ingress.RouteLimits {
		out := &ingress.RouteLimits{TimeoutMS: l.TimeoutMS, IdleMS: l.IdleMS, ResponseMS: l.ResponseMS, BodyBytes: l.BodyBytes, Requests: s.MaxRequests}
		if l.Requests > 0 {
			out.Requests = min(l.Requests, s.MaxRequests)
		}
		return out
	}
	s.Routes = []ingress.Route{{ID: "registry", Host: host, Prefix: "/", Service: "registry", Gateway: m.Gateway, Limits: route(m.Limits), BlobLimits: route(m.BlobLimits)}}
	s.Services = []ingress.Service{{ID: "registry", Backends: []ingress.BackendSpec{{ID: "registry", Task: registryIngressTask + entry.Spec.Tenant + "/" + entry.Spec.ID, Network: tenancy.SystemNetwork, Node: entry.Spec.Node, Generation: 1, Revision: entry.Revision, Address: backend.addr, Port: backend.port, Weight: 1, Capacity: s.MaxRequests, HealthPath: registryHealthPath, TLS: &ingress.BackendTLS{ServerName: host}}}}}
	raw, err := json.Marshal(s)
	if err != nil {
		return ingress.Spec{}, err
	}
	return ingress.DecodeSpec(string(raw))
}
