// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/rolebudget"
	"github.com/jay94ks/seafield/internal/storage"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Dependencies owns the actual Network reference. Acquire is idempotent for
// this stable consumer, Release settles precisely that original generation.
type Dependencies interface {
	Acquire(context.Context, BackendSpec, string) error
	Release(context.Context, BackendSpec, string) error
}
type instanceRecord struct {
	Update               *backendUpdate `json:",omitempty"`
	Schema               uint8
	Revision, Generation uint64
	Spec                 Spec
	Balances             map[string]BalanceJournal
	Gone                 bool
	Native               string `json:",omitempty"`
	// Leaving is, per service the listener's service list dropped while a
	// request still runs on it, when that began and how long it counts.
	// Node-local, kept across a restart.
	Leaving map[string]leaveStamp `json:",omitempty"`
	// Standing names the backends of kept services that are listed although
	// the committed view no longer has them, because none it has is healthy
	// here yet (service_move.go).
	Standing []string `json:",omitempty"`
	// Joining and Held: a move that adds services and drops others first lets
	// the added ones join and become healthy while the dropped ones (Held) go
	// on serving; only then do they leave.
	Joining, Held []string `json:",omitempty"`
}
type Observation struct {
	Backends        []BackendObservation `json:",omitempty"`
	DrainedBackends []BackendObservation `json:",omitempty"`
	// HeldBackends are all generations the listener still keeps, serving,
	// failing or draining: one that is not among them left it for good.
	HeldBackends          []BackendObservation `json:",omitempty"`
	Revision, Generation  uint64
	Ready, Draining, Gone bool
	Started               bool `json:",omitempty"`
	// Updating: a pending membership update is not finished (backends being
	// acquired, requests still pinned to a service or backend that leaves).
	Updating            bool `json:",omitempty"`
	Requests            int
	Listeners           map[string]string
	Error               string
	ProxyFailures       uint64                   `json:",omitempty"`
	LastProxyFailure    string                   `json:",omitempty"`
	LastProxyFailureMS  int64                    `json:",omitempty"`
	HealthFailures      uint64                   `json:",omitempty"`
	LastHealthFailure   string                   `json:",omitempty"`
	LastHealthFailureMS int64                    `json:",omitempty"`
	Certificates        []CertificateObservation `json:",omitempty"`
	// Serving is Ready without the services' backends, Unready the services
	// that have no healthy one.
	Serving bool
	Unready []string
}
type BackendObservation struct {
	Task                 string
	Generation, Revision uint64
}
type Manager struct {
	// roles is the budget the node's roles share, nil until the node makes
	// it (role_budget.go); budgetRefusing says a refusal was logged.
	roles          atomic.Pointer[rolebudget.Budget]
	budgetRefusing atomic.Bool
	// slow bounds the slow request log.
	slow slowLog
	// realtimeLeave replaces the default leave wait in tests (0 = default).
	realtimeLeave time.Duration
	// leaveLongest and stopLongest replace the constants of the same names.
	leaveLongest, stopLongest time.Duration
	connectionSequence        atomic.Uint64
	// health is the node's shared check state (health_hub.go).
	health healthHub
	// restarts are the nodes that said they shut down (restart_hold.go).
	restarts     restartBook
	trafficHolds atomic.Pointer[map[string]string]
	// treeLast is, per tree slot address, the candidate that last served it from a
	// listener that moves its service list (live, node-local): a path whose
	// entry moves to a service that has no healthy backend here yet keeps
	// going to it until the new one is up.
	treeLast                sync.Map
	controls                []RuntimeControl
	controlRevision         uint64
	controlsInitialized     bool
	gatewaySerial           sync.Mutex
	gatewayRetirements      []*sharedGateway
	gatewayConfiguration    GatewayConfiguration
	gatewayClusterAddresses []netip.Addr
	gatewayRevision         uint64
	gatewayError            string
	mu                      sync.Mutex
	db                      *storage.DB
	ctx                     context.Context
	deps                    Dependencies
	instances               map[string]*instance
	// gone is what is kept of an instance that retired (Gone, drained, its
	// goroutines stopped): its key, revision and generation, nothing else, so
	// its Spec, balances and leases are freed. It answers Observe as Gone and
	// holds the floor a later source must pass (goneStub).
	gone   map[string]goneStub
	closed bool
	certMu sync.Mutex
	// certRechecks are the hosts whose background load runs; the channel
	// closes when it ends (certMu).
	certRechecks map[string]chan struct{}
	// certLoadSlots bounds the loads that run at once (certMu for the make).
	certLoadSlots     chan struct{}
	certificateSource CertificateSource
	// certificateLocalSource reads this node's own committed state (see SetLocalCertificateSource).
	certificateLocalSource CertificateSource
	certificateCache       map[string]certificateState
	backendTrust           backendTrust
	gatewayMu              sync.Mutex
	gateways               map[string]*sharedGateway
	gatewayClasses         map[netip.Addr]string
	management             *Management
	node                   string
	eventMu                sync.Mutex
	eventSink              func(Event)
	acme                   atomic.Pointer[acmeForward]
	enroll                 atomic.Pointer[nodeEnroll]
	// bindHost is the host of the node's bind address (node.yaml bind,
	// else listen): an external gateway address that is not on this node
	// listens there (sharedGateway.listenAddress).
	bindHost atomic.Pointer[netip.Addr]
	// limits are node.yaml modules.ingress.limits (SetLimits).
	limits atomic.Pointer[Limits]
	// realtime is the open realtime connections of all instances.
	realtime  atomic.Int64
	spool     *spoolStore
	tree      atomic.Pointer[treeRouter]
	appLimits atomic.Pointer[map[AppSlot]RouteLimits]
	// fileRules are the `errors` of the apps' ingress lines.
	fileRules atomic.Pointer[map[AppSlot][]FileRule]
	// appGateways is the gateway kind of the apps' own ingress lines
	// (SetAppGateways).
	appGateways atomic.Pointer[map[AppEntry]string]
	treeOpen    atomic.Bool
	// domainCert is ingress-domain-cert-v1 (SetDomainCert).
	domainCert atomic.Bool
	// treeReadyCh closes on the first installed and open tree (tree_ready.go).
	treeReadyMu sync.Mutex
	treeReadyCh chan struct{}
	// openedAt starts the one wait for the first tree (tree_ready.go).
	openedAt time.Time
	treeApps atomic.Pointer[map[string]gatewayBinding]
	// self is this node's name (SetBlocks), read lock-free by the tree's
	// Placement judgment; empty until known.
	self               atomic.Pointer[string]
	slotHolds          atomic.Pointer[map[string]SlotHold]
	routableMu         sync.Mutex
	routableTransports map[string]*http.Transport
}

func Open(ctx context.Context, path string, deps Dependencies) (*Manager, error) {
	if ctx == nil || deps == nil {
		return nil, refuse("open ingress manager: context or dependencies missing")
	}
	db, err := storage.Open(path)
	if err != nil {
		return nil, err
	}
	m := &Manager{db: db, ctx: ctx, deps: deps, instances: map[string]*instance{}, gone: map[string]goneStub{}, management: NewManagement(), gateways: map[string]*sharedGateway{}, openedAt: time.Now()}
	// Without the directory a slow receiver only holds its sender back.
	if m.spool, err = openSpoolStore(filepath.Join(filepath.Dir(path), "spool")); err != nil {
		logsub.Warnf(logsub.Ingress, "ingress: long-lived connections are not spooled to disk: %v", err)
		m.spool = nil
	}
	rows, err := db.Scan("instance/")
	if err == nil {
		for key, b := range rows {
			var r instanceRecord
			if err = json.Unmarshal(b, &r); err != nil {
				break
			}
			if r.Schema != 1 || r.Revision == 0 || r.Generation == 0 {
				err = refuse("%s: stored record schema %d revision %d generation %d (schema must be 1, revision and generation set)", key, r.Schema, r.Revision, r.Generation)
				break
			}
			if _, err = decodeFor(strings.TrimPrefix(key, "instance/"), marshal(r.Spec)); err != nil {
				break
			}
			if len(r.Balances) != len(r.Spec.Services) {
				err = refuse("%s: stored record has %d balancer journals for %d services", key, len(r.Balances), len(r.Spec.Services))
				break
			}
			if err = validateRecordFor(strings.TrimPrefix(key, "instance/"), r); err != nil {
				break
			}
			// The exclusive module DB plus process-owned listeners proves every
			// prior request socket is gone. Preserve floors, settle only its pins.
			for _, svc := range r.Spec.Services {
				j, ok := r.Balances[svc.ID]
				if !ok {
					err = refuse("%s: stored record has no balancer journal for service %s", key, svc.ID)
					break
				}
				var bal *Balancer
				bal, err = RestoreBalancer(j)
				if err != nil {
					break
				}
				for _, br := range j.Backends {
					for _, pin := range br.Pins.Active {
						if err = bal.Release(BackendLease{Backend: br.Spec.ID, Lease: pin}); err != nil {
							break
						}
					}
					if err != nil {
						break
					}
					v := br.Spec
					v.Healthy = false
					if err = bal.Update(v); err != nil {
						break
					}
				}
				if err != nil {
					break
				}
				r.Balances[svc.ID] = bal.Checkpoint()
			}
			if err != nil {
				break
			}
			name := strings.TrimPrefix(key, "instance/")
			if name == "" {
				err = refuse("stored record key %q has no instance name", key)
				break
			}
			if r.Gone {
				m.gone[name] = goneStub{r.Revision, r.Generation}
				continue
			}
			i := newInstance(m, name, r)
			// Its requests wait for the first checks of the backends.
			i.startingUntil = time.Now().Add(restartHold)
			if err = i.save(r); err != nil {
				break
			}
			m.instances[name] = i
		}
	}
	if err == nil {
		err = m.loadSlotHolds()
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	m.refreshTreeAppsLocked()
	return m, nil
}

// goneStub is the floor a retired instance leaves: a later source of its key
// must be of a newer generation (a retired generation drains and cannot
// serve again) and of no older revision.
type goneStub struct{ Revision, Generation uint64 }

func (g goneStub) refusal(revision, generation uint64) string {
	switch {
	case revision < g.Revision:
		return fmt.Sprintf("revision %d is older than the kept %d", revision, g.Revision)
	case generation < g.Generation:
		return fmt.Sprintf("generation %d is older than the kept %d", generation, g.Generation)
	case generation == g.Generation:
		return fmt.Sprintf("generation %d drained and cannot serve again", generation)
	}
	return ""
}

// decodeFor decodes with the node-local verdict only for a local instance key.
func decodeFor(key, value string) (Spec, error) {
	if strings.HasPrefix(key, LocalInstancePrefix) {
		return decodeSpec(value, true)
	}
	// The instance of a gateway-only node's own goal serves from granted
	// backends its goal's spec marks (Spec.ViaGrant); any other instance
	// still refuses a grant.
	if s, err := decodeSpec(value, true); err == nil && s.ViaGrant {
		return s, nil
	}
	return decodeSpec(value, false)
}

func validateRecord(r instanceRecord) error { return validateRecordFor("", r) }

func validateRecordFor(key string, r instanceRecord) error {
	if err := validateBackendUpdate(key, r); err != nil {
		return err
	}
	for _, svc := range r.Spec.Services {
		j, ok := r.Balances[svc.ID]
		if !ok || len(j.Backends) != len(svc.Backends) || j.MaxAge != uint64(r.Spec.HealthIntervalMS*3+r.Spec.DialTimeoutMS+r.Spec.ResponseHeaderTimeoutMS) {
			return refuse("service %s: balancer journal present=%v holds %d backends (spec lists %d), max age %d (spec derives %d)", svc.ID, ok, len(j.Backends), len(svc.Backends), j.MaxAge, uint64(r.Spec.HealthIntervalMS*3+r.Spec.DialTimeoutMS+r.Spec.ResponseHeaderTimeoutMS))
		}
		if _, err := RestoreBalancer(j); err != nil {
			return err
		}
		for _, v := range j.Backends {
			b, ok := backendByID(Spec{Services: []Service{svc}}, v.Spec.ID, v.Spec.Generation)
			if !ok || v.Spec.Weight != b.Weight || v.Spec.Capacity != b.Capacity || v.Spec.Draining != backendDraining(r, b) && !(v.Spec.Draining && successorEntering(r, b)) || r.Gone && len(v.Pins.Active) != 0 {
				return refuse("service %s backend %s generation %d: in spec=%v, journal weight/capacity/draining %d/%d/%v vs spec %d/%d/%v, retired with %d requests pinned", svc.ID, v.Spec.ID, v.Spec.Generation, ok, v.Spec.Weight, v.Spec.Capacity, v.Spec.Draining, b.Weight, b.Capacity, backendDraining(r, b), len(v.Pins.Active))
			}
		}
	}
	if r.Gone && !r.Spec.Lifecycle.Drain {
		return refuse("retired instance whose spec is not draining")
	}
	return nil
}

// sourceRefusal says why Reconcile refuses source s over the kept record
// old, "" when it does not.
func sourceRefusal(key string, old instanceRecord, revision, generation uint64, s Spec, dynamic, annotations bool) string {
	switch {
	case revision < old.Revision:
		return fmt.Sprintf("revision %d is older than the kept %d", revision, old.Revision)
	case generation < old.Generation:
		return fmt.Sprintf("generation %d is older than the kept %d", generation, old.Generation)
	case revision == old.Revision && marshal(s) != marshal(old.Spec) && !dynamic && !annotations:
		return fmt.Sprintf("revision %d changed its source", revision)
	case revision == old.Revision && generation == old.Generation && !sameServiceIDs(s, withoutLeaving(old)):
		return fmt.Sprintf("revision %d changed its service list", revision)
	case generation > old.Generation && s.Continues != "":
		return fmt.Sprintf("generation %d continues native %q of generation %d: a new generation starts its own identity", generation, s.Continues, old.Generation)
	case generation == old.Generation && !sameNative(s, old.Spec):
		if s.Owner != old.Spec.Owner {
			return fmt.Sprintf("generation %d changed its owner", generation)
		}
		return fmt.Sprintf("generation %d changed its native source", generation)
	case generation == old.Generation && continuesRefusal(key, generation, old.Spec, s) != "":
		return continuesRefusal(key, generation, old.Spec, s)
	case generation == old.Generation && old.Spec.Lifecycle.Drain && !s.Lifecycle.Drain:
		return fmt.Sprintf("generation %d drains and cannot serve again", generation)
	case generation > old.Generation && !old.Gone:
		return fmt.Sprintf("generation %d before the kept %d is gone", generation, old.Generation)
	}
	return ""
}

// withoutLeaving is the kept spec without the services the list dropped and
// that only a running request holds.
func withoutLeaving(r instanceRecord) Spec {
	s := r.Spec
	s.Services = slices.DeleteFunc(slices.Clone(s.Services), func(service Service) bool {
		_, leaving := r.Leaving[service.ID]
		return leaving || slices.Contains(r.Held, service.ID)
	})
	for n, service := range s.Services {
		s.Services[n].Backends = slices.DeleteFunc(slices.Clone(service.Backends), func(b BackendSpec) bool {
			return slices.Contains(r.Standing, backendKey(service.ID, b))
		})
	}
	return s
}

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }

// sameNative says a and b are one native listener. With ServiceSet on either
// side the service list is not compared: it is the part allowed to move.
func sameNative(a, b Spec) bool {
	if a.ServiceSet || b.ServiceSet {
		return nativeSpec(withoutServices(a)) == nativeSpec(withoutServices(b))
	}
	return nativeSpec(a) == nativeSpec(b)
}

// sameServiceIDs says a and b list the same services: the list is a committed
// decision, so one revision never names two of them.
func sameServiceIDs(a, b Spec) bool {
	if len(a.Services) != len(b.Services) {
		return false
	}
	ids := map[string]bool{}
	for _, v := range a.Services {
		ids[v.ID] = true
	}
	for _, v := range b.Services {
		if !ids[v.ID] {
			return false
		}
	}
	return true
}

func withoutServices(s Spec) Spec {
	s.Services, s.ServiceSet, s.Continues = nil, false, ""
	return s
}

// continuesRefusal says why s may not carry on the kept record old: a spec
// with ServiceSet must name the native the record runs under (the kept
// Continues, or the ID the unmarked record has), and a marked record never
// goes back to an unmarked spec.
func continuesRefusal(key string, generation uint64, old Spec, s Spec) string {
	switch {
	case old.ServiceSet && !s.ServiceSet:
		return fmt.Sprintf("generation %d drops the service set mark of its native", generation)
	case !s.ServiceSet:
		return ""
	}
	want := old.Continues
	if !old.ServiceSet {
		want = ManagedNativeID(key, generation, old)
	}
	if s.Continues != want {
		return fmt.Sprintf("generation %d continues native %q, not the kept %q", generation, s.Continues, want)
	}
	return ""
}

func nativeSpec(s Spec) string {
	s.Lifecycle.Proof = nil
	s.Lifecycle.Drain = false
	s.Lifecycle.Nonce = [16]byte{}
	s.Tenant, s.App = "", ""
	s.SystemWildcard = false         // derived route authority, not a physical listener setting
	s.Listeners, s.Routes = nil, nil // unread: the tree routes, shared gateways listen
	s.Services = append([]Service(nil), s.Services...)
	for at := range s.Services {
		s.Services[at].Balance = nil
		s.Services[at].Source = nil
		s.Services[at].Backends = append([]BackendSpec(nil), s.Services[at].Backends...)
		for b := range s.Services[at].Backends {
			s.Services[at].Backends[b].Node = ""
			s.Services[at].Backends[b].Labels = nil
			s.Services[at].Backends[b].Version = ""
		}
	}
	if s.DynamicBackends {
		s.BindingRevision = 0
		s.Services = append([]Service(nil), s.Services...)
		for at := range s.Services {
			s.Services[at].Backends = nil
		}
	}
	return marshal(s)
}
func consumer(key string, generation uint64, backend string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", key, generation, backend)))
	return fmt.Sprintf("ingress/%x", h[:])
}
func newRecord(revision, generation uint64, s Spec) (instanceRecord, error) {
	r := instanceRecord{Schema: 1, Revision: revision, Generation: generation, Spec: s, Balances: map[string]BalanceJournal{}}
	for _, svc := range s.Services {
		b, _ := NewBalancer(uint64(s.HealthIntervalMS*3 + s.DialTimeoutMS + s.ResponseHeaderTimeoutMS))
		// An older surge generation enters first so its successor can take the ID.
		ordered := slices.Clone(svc.Backends)
		slices.SortStableFunc(ordered, func(a, b BackendSpec) int { return cmp.Compare(a.Generation, b.Generation) })
		for _, v := range ordered {
			if err := b.Update(Backend{ID: v.ID, Generation: v.Generation, Weight: v.Weight, Capacity: v.Capacity, Draining: s.Lifecycle.Drain || v.Draining}); err != nil {
				return r, err
			}
		}
		r.Balances[svc.ID] = b.Checkpoint()
	}
	return r, nil
}

// Reconcile consumes one immutable committed source. Inactive/absent sources
// cannot silently abandon a live listener or a reference from an older source.
func (m *Manager) Reconcile(ctx context.Context, key string, revision, generation uint64, s *Spec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.refreshTreeAppsLocked()
	if m.closed || key == "" || len(key) > 512 || revision == 0 || generation == 0 {
		return refuse("reconcile %q: manager closed=%v, key length %d (1..512), revision %d, generation %d (both must be set)", key, m.closed, len(key), revision, generation)
	}
	i := m.instances[key]
	fresh := false
	if i == nil {
		if stub, retired := m.gone[key]; retired {
			if s == nil {
				if m.management != nil {
					m.management.ForgetMetrics(key)
				}
				return nil
			}
			if s.Lifecycle.Drain && generation == stub.Generation && revision >= stub.Revision {
				return nil // asked to drain what has already retired
			}
			if reason := stub.refusal(revision, generation); reason != "" {
				return fmt.Errorf("%w: %s %s", ErrRoute, key, reason)
			}
			// A newer generation starts a fresh instance; nothing of the
			// retired one is carried over.
			delete(m.gone, key)
		}
	}
	if s == nil {
		if i == nil {
			return nil
		}
		i.mu.Lock()
		defer i.mu.Unlock()
		if !i.record.Gone {
			return refuse("%s: forget asked for an instance that is not retired", key)
		}
		if m.management != nil {
			m.management.ForgetMetrics(key)
		}
		return nil
	}
	canonical, err := decodeFor(key, marshal(*s))
	if err != nil {
		return err
	}
	s = &canonical
	if i != nil {
		i.mu.Lock()
		old := i.record
		dynamic := s.DynamicBackends && old.Spec.DynamicBackends && generation == old.Generation && sameNative(*s, old.Spec) && !old.Spec.Lifecycle.Drain && !s.Lifecycle.Drain
		annotations := generation == old.Generation && annotationSpec(*s) == annotationSpec(old.Spec)
		// A draining dynamic instance keeps only the source's lifecycle and
		// binding revision (see the save below), so the same revision read
		// again differs from the kept spec in its backends. That is the
		// record's own shape, not a changed source.
		draining := s.DynamicBackends && old.Spec.DynamicBackends && generation == old.Generation && sameNative(*s, old.Spec) && old.Spec.Lifecycle.Drain && s.Lifecycle.Drain
		if reason := sourceRefusal(key, old, revision, generation, *s, dynamic || draining, annotations); reason != "" {
			i.mu.Unlock()
			return fmt.Errorf("%w: %s %s", ErrRoute, key, reason)
		}
		i.mu.Unlock()
		if dynamic {
			if err := m.reconcileBackends(ctx, i, revision, generation, *s); err != nil {
				return err
			}
			i.mu.Lock()
			pending := i.record.Update != nil
			i.mu.Unlock()
			if pending {
				return nil // unchanged peers and original request leases continue
			}
		}
		if generation > old.Generation {
			i = newInstance(m, key, instanceRecord{})
			fresh = true
		}
	}
	if i == nil {
		i = newInstance(m, key, instanceRecord{})
		fresh = true
	}
	i.mu.Lock()
	if i.record.Schema == 0 {
		r, err := newRecord(revision, generation, *s)
		if err != nil {
			i.mu.Unlock()
			return err
		}
		if err = i.save(r); err != nil {
			i.mu.Unlock()
			return err
		}
		if fresh {
			m.instances[key] = i
		}
	} else if revision != i.record.Revision || annotationSpec(*s) == annotationSpec(i.record.Spec) && marshal(*s) != marshal(i.record.Spec) {
		r := i.copyRecord()
		r.Revision = revision
		if s.DynamicBackends && s.Lifecycle.Drain {
			r.Spec.Lifecycle = s.Lifecycle
			r.Spec.BindingRevision = max(r.Spec.BindingRevision, s.BindingRevision)
		} else {
			r.Spec = *s
		}
		if s.Lifecycle.Drain {
			for name, j := range r.Balances {
				b, _ := RestoreBalancer(j)
				for _, br := range j.Backends {
					v := br.Spec
					v.Draining = true
					if err := b.Update(v); err != nil {
						i.mu.Unlock()
						return err
					}
				}
				r.Balances[name] = b.Checkpoint()
			}
		}
		if err := i.save(r); err != nil {
			i.mu.Unlock()
			return err
		}
	}
	err = i.retryReturns()
	if i.record.Gone {
		i.mu.Unlock()
		return nil
	}
	drain := i.record.Spec.Lifecycle.Drain
	actual := i.record.Spec
	active := i.requests()
	i.mu.Unlock()
	if err != nil {
		return err
	}
	if drain {
		if active != 0 {
			return nil
		}
		if err = i.stop(); err != nil {
			return err
		}
		for _, svc := range actual.Services {
			for _, b := range svc.Backends {
				if err = m.releaseBackend(ctx, b, backendConsumer(key, generation, actual, b)); err != nil {
					return err
				}
			}
		}
		if err = m.returnPendingBackends(ctx, i); err != nil {
			return err
		}
		i.mu.Lock()
		defer i.mu.Unlock()
		r := i.copyRecord()
		r.Gone = true
		r.Update = nil
		if err := i.save(r); err != nil {
			return err
		}
		if m.management != nil {
			m.management.ForgetMetrics(key)
		}
		// Retired and drained: free the instance, keep its floor.
		m.gone[key] = goneStub{r.Revision, r.Generation}
		delete(m.instances, key)
		return nil
	}
	// Each backend on its own: one whose path is not open yet does not
	// keep the others from serving (backend_acquire.go).
	acquired := m.acquireBackends(ctx, i, generation, *s)
	if err = i.start(); err != nil {
		return err
	}
	if acquired != nil {
		return errors.Join(ErrBackendsPending, acquired)
	}
	return nil
}
func (m *Manager) Observe(key string) (Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.instances[key]
	if stub, retired := m.gone[key]; !m.closed && i == nil && retired {
		return Observation{Revision: stub.Revision, Generation: stub.Generation, Draining: true, Gone: true, Listeners: map[string]string{}}, nil
	}
	if m.closed || i == nil {
		return Observation{}, refuse("observe %q: manager closed=%v, instance kept=%v", key, m.closed, i != nil)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	o := Observation{Revision: i.record.Revision, Generation: i.record.Generation, Draining: i.record.Spec.Lifecycle.Drain, Gone: i.record.Gone, Requests: i.requests(), Listeners: map[string]string{}}
	o.Started = i.started
	o.ProxyFailures, o.LastProxyFailure, o.LastProxyFailureMS = i.proxyFailures, i.lastProxyFailure, i.lastProxyFailureMS
	o.HealthFailures, o.LastHealthFailure, o.LastHealthFailureMS = i.healthFailures, i.lastHealthFailure, i.lastHealthFailureMS
	if o.LastHealthFailure != "" {
		o.LastHealthFailure = checkFailureText(i.lastHealthFailureAsk, o.LastHealthFailure, i.lastHealthFailureOn)
	}
	i.clearJoining(uint64(time.Now().UnixMilli()))
	o.Updating = i.moving(time.Now())
	for id, n := range i.leaveExpired(time.Now()) {
		logsub.Changed(logsub.Ingress, "service-leave/"+key+"/"+id, "ingress %s: service %s left the list; its leave limit passed with %d request(s) still running, the move is reported done and its backends are returned when they end", key, id, n)
	}
	o.Draining = o.Draining || i.controlDraining.Load()
	o.Ready = i.started && !o.Draining && i.failed == nil
	o.Serving = o.Ready
	type taskEvidence struct {
		row                   BackendObservation
		available, allDrained bool
	}
	// One row per Task generation: during a same-node surge the successor
	// serves while the older generation of the same Task drains.
	tasks := map[BackendObservation]taskEvidence{}
	for service, j := range i.record.Balances {
		healthy := false
		for _, b := range j.Backends {
			declared, exists := backendByID(i.record.Spec, b.Spec.ID, b.Spec.Generation)
			available := exists && !declared.Suspended && b.Spec.Healthy && !b.Spec.Draining
			healthy = healthy || available
			if exists && i.record.Spec.DynamicBackends {
				row := BackendObservation{Task: declared.Task, Generation: declared.Generation, Revision: declared.Revision}
				prior, known := tasks[row]
				if !known {
					prior = taskEvidence{row: row, allDrained: true}
				}
				prior.available = prior.available || available
				prior.allDrained = prior.allDrained && i.started && i.failed == nil && b.Spec.Draining && len(b.Pins.Active) == 0
				tasks[row] = prior
			}
		}
		o.Ready = o.Ready && healthy
		if !healthy {
			o.Unready = append(o.Unready, service)
		}
	}
	slices.Sort(o.Unready)
	for _, evidence := range tasks {
		o.HeldBackends = append(o.HeldBackends, evidence.row)
		if evidence.available {
			o.Backends = append(o.Backends, evidence.row)
		}
		if evidence.allDrained {
			o.DrainedBackends = append(o.DrainedBackends, evidence.row)
		}
	}
	byTask := func(a, b BackendObservation) int {
		if d := strings.Compare(a.Task, b.Task); d != 0 {
			return d
		}
		return cmp.Compare(a.Generation, b.Generation)
	}
	slices.SortFunc(o.Backends, byTask)
	slices.SortFunc(o.DrainedBackends, byTask)
	slices.SortFunc(o.HeldBackends, byTask)
	if i.failed != nil {
		o.Error = i.failed.Error()
	}
	o.Certificates = m.certificateObservations(i.record.Spec)
	return o, nil
}
func (m *Manager) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.instances))
	for k := range m.instances {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RetiredKeys are the keys of instances that retired and were freed (see
// Manager.gone); Keys lists only the instances held.
func (m *Manager) RetiredKeys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.gone))
	for k := range m.gone {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Forget drops the retired stub and the persisted Gone record of every key in
// keys that is retired. The caller passes the keys that no longer appear in
// the committed goals: the view a node reconciles from only moves forward, so
// no older generation of such a key comes back. Held instances are untouched.
func (m *Manager) Forget(keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	drop := map[string][]byte{}
	for _, k := range keys {
		if _, ok := m.gone[k]; ok {
			drop["instance/"+k] = nil
		}
	}
	if len(drop) == 0 {
		return nil
	}
	if err := m.db.Write(drop); err != nil {
		return err
	}
	for _, k := range keys {
		delete(m.gone, k)
	}
	return nil
}

// Held is how many instances the manager keeps in memory.
func (m *Manager) Held() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.instances)
}

func (m *Manager) Close() error {
	m.DrainGateways()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	var err error
	for _, i := range m.instances {
		err = errors.Join(err, i.stop())
	}
	m.gatewayMu.Lock()
	gateways := append([]*sharedGateway(nil), m.gatewayRetirements...)
	for _, g := range m.gateways {
		gateways = append(gateways, g)
	}
	m.gatewayMu.Unlock()
	for _, g := range gateways {
		g.stop()
	}
	return errors.Join(err, m.db.Close())
}

// gatewayDrainWait bounds how long Close lets the gateways' requests in
// flight finish (lab 2026-12-06 11:53: a request on the stopping sfcd got
// "connection reset" from the hard close). The listening sockets stay in
// the systemd fd store, so new connections queue for the next sfcd.
var gatewayDrainWait = 10 * time.Second

// DrainGateways stops the gateways from accepting and waits, at most
// gatewayDrainWait, for their requests in flight. Close runs it before the
// instances stop; the app runtime runs it first of all, before it cancels
// the context those requests run under (lab 2026-12-06 12:24 KST: a
// request on the stopping sfcd still got "connection reset" because the
// runtime cancelled first and reached ingress.Close only much later). A
// second call does nothing.
func (m *Manager) DrainGateways() {
	m.gatewayMu.Lock()
	gateways := make([]*sharedGateway, 0, len(m.gateways))
	for _, g := range m.gateways {
		gateways = append(gateways, g)
	}
	m.gatewayMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), gatewayDrainWait)
	defer cancel()
	var wg sync.WaitGroup
	for _, g := range gateways {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.mu.Lock()
			listening := g.listener != nil
			g.mu.Unlock()
			if g.drain(ctx) == nil && listening {
				g.manager.emit(Event{Kind: "ingress-listener-down", Gateway: g.kind})
			}
		}()
	}
	wg.Wait()
}

// Endpoint is one transport port the ingress on this node listens on.
type Endpoint struct {
	Proto string // tcp or udp
	Port  uint16
}

// ListenEndpoints is every port this node's ingress listens on or is about
// to: the shared gateways and each instance's own listeners, UDP too for
// HTTP/3. The node firewall keeps them open.
func (m *Manager) ListenEndpoints() []Endpoint {
	out := []Endpoint{}
	add := func(l Listener) {
		a, err := netip.ParseAddrPort(l.Address)
		if l.Shared != "" || err != nil || a.Port() == 0 {
			return
		}
		out = append(out, Endpoint{Proto: "tcp", Port: a.Port()})
		if l.HTTP3 {
			out = append(out, Endpoint{Proto: "udp", Port: a.Port()})
		}
	}
	m.gatewayMu.Lock()
	for _, g := range m.gateways {
		add(g.definition)
	}
	m.gatewayMu.Unlock()
	m.mu.Lock()
	for _, i := range m.instances {
		i.mu.Lock()
		if !i.record.Gone {
			for _, l := range i.record.Spec.Listeners {
				add(l)
			}
		}
		i.mu.Unlock()
	}
	m.mu.Unlock()
	return out
}

// SetNodeBind gives the node's bind address (node.yaml bind, else listen,
// "IP:port"); an unparsable one leaves the wildcard.
func (m *Manager) SetNodeBind(address string) {
	if a, err := netip.ParseAddrPort(address); err == nil {
		host := a.Addr().Unmap()
		m.bindHost.Store(&host)
	}
}

func (m *Manager) nodeBindHost() netip.Addr {
	if p := m.bindHost.Load(); p != nil {
		return *p
	}
	return netip.Addr{}
}
