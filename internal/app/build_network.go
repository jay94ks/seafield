// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/miekg/dns"
)

// Every image build runs in a network of its own: a /29 that only this
// node knows. Its record is written first and deleted last, so the tenant
// isolation holds it for as long as anything of it can exist.
const buildNetworkPrefix = "build-network/"

type buildNetworkRecord struct {
	Schema    uint8
	Job       [32]byte
	Tenant    string
	Container string
	Prefix    netip.Prefix
}

func (b buildNetworkRecord) key() string { return buildNetworkPrefix + hex.EncodeToString(b.Job[:]) }

// address is the container's: the gateway takes the first host.
func (b buildNetworkRecord) address() netip.Addr { return b.Prefix.Addr().Next().Next() }

const buildNetworkMTU = 1450

type buildNetworks struct{ r *Runtime }

// buildResolvers is sfcd's resolver on each build network's gateway, so
// that the domains of the tenant's list open what the build resolves.
type buildResolvers struct {
	mu   sync.Mutex
	byID map[[32]byte]*clusterAppResolver
	// names is what each build's resolver answered: the name asked for by
	// address, so that a refused address can be named.
	names map[[32]byte]map[netip.Addr]string
}

func (r *Runtime) buildNetworkRecords() ([]buildNetworkRecord, error) {
	if r.reports == nil {
		return nil, nil
	}
	rows, err := r.reports.ScanBounded(buildNetworkPrefix, 4096, 4<<20)
	if err != nil {
		return nil, err
	}
	// The records that can be read come back with the error for the others,
	// so that one of them does not take the isolation of the rest away.
	var out []buildNetworkRecord
	var unread []error
	for key, raw := range rows {
		var b buildNetworkRecord
		err := json.Unmarshal(raw, &b)
		if err == nil {
			// What the isolation and the engine are built from has to hold.
			_, err = network.BuildBridge(r.owner, b.Job, b.Prefix, buildNetworkMTU)
		}
		if err != nil || b.Schema != 1 || b.key() != key || b.Tenant == "" || b.Container == "" {
			unread = append(unread, fmt.Errorf("build network record %s cannot be read", key))
			continue
		}
		out = append(out, b)
	}
	return out, errors.Join(unread...)
}

// record is the job's record. Another job's unreadable record does not
// matter here; the job's own one is an error.
func (b *buildNetworks) record(job [32]byte) (buildNetworkRecord, bool, error) {
	rows, unread := b.r.buildNetworkRecords()
	for _, row := range rows {
		if row.Job == job {
			return row, true, nil
		}
	}
	if unread == nil {
		return buildNetworkRecord{}, false, nil
	}
	own := buildNetworkRecord{Job: job}.key()
	raw, err := b.r.reports.ScanBounded(own, 1, 64<<10)
	if err != nil {
		return buildNetworkRecord{}, false, err
	}
	if _, held := raw[own]; held {
		return buildNetworkRecord{}, false, unread
	}
	return buildNetworkRecord{}, false, nil
}

func (b *buildNetworks) spec(row buildNetworkRecord) (network.BridgeSpec, error) {
	return network.BuildBridge(b.r.owner, row.Job, row.Prefix, buildNetworkMTU)
}

func (b *buildNetworks) joined(row buildNetworkRecord, name string) imagebuild.JobNetwork {
	return imagebuild.JobNetwork{Name: name, Address: row.address(), ResolvConf: b.resolvConf(row.Job)}
}

// resolvConf names sfcd's resolver on the build network's gateway.
func (b *buildNetworks) resolvConf(job [32]byte) string {
	return filepath.Join(b.r.stateDir, "build-resolv", hex.EncodeToString(job[:]))
}

func (b *buildNetworks) writeResolvConf(row buildNetworkRecord) error {
	path := b.resolvConf(row.Job)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("nameserver "+row.Prefix.Addr().Next().String()+"\noptions timeout:2 attempts:3\n"), 0o644)
}

func (b *buildNetworks) name(row buildNetworkRecord) (string, error) {
	s, err := b.spec(row)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	id, err := b.r.docker.Identity("bridge", network.BuildBridgeKey(row.Job), reconcile.Resource{Generation: 1, Present: true, Spec: string(raw)})
	return id.Name, err
}

// Current is the job's network, when it has one.
func (b *buildNetworks) Current(spec imagebuild.JobSpec) (imagebuild.JobNetwork, bool, error) {
	row, ok, err := b.record(spec.Digest())
	if err != nil || !ok {
		return imagebuild.JobNetwork{}, false, err
	}
	name, err := b.name(row)
	return b.joined(row, name), err == nil, err
}

// pick chooses a prefix clear of every committed pool, running build and
// route of this host.
func (b *buildNetworks) pick(job [32]byte, projection control.ResourceProjection) (netip.Prefix, error) {
	var taken []network.TakenPrefix
	for _, definition := range projection.Resources.Networks.AllNetworks() {
		for _, pool := range definition.Pools {
			taken = append(taken, network.TakenPrefix{Prefix: pool.Prefix, Holder: "a network of " + definition.Scope()})
		}
	}
	// A record that cannot be read may still have a network: its route on
	// this host keeps the prefix taken.
	rows, unread := b.r.buildNetworkRecords()
	if unread != nil {
		logsub.WarnEvery(logsub.Network, "build-records", time.Minute, "%v; it is left out", unread)
	}
	for _, row := range rows {
		taken = append(taken, network.TakenPrefix{Prefix: row.Prefix, Holder: "another running build"})
	}
	routes, err := network.HostRoutes()
	if err != nil {
		return netip.Prefix{}, err
	}
	return network.PickBuildPool(job, append(taken, routes...))
}

// isolate applies the tenant isolation with the records as they are now.
func (b *buildNetworks) isolate(ctx context.Context) error {
	view, err := b.r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	projection, err := b.r.controlPolicy.ReadProjection(view.State)
	if err != nil {
		return err
	}
	return b.r.reconcileTenantIsolation(ctx, view, *projection)
}

// Attach makes the job's network, or confirms the one it has: record,
// isolation, then the engine network.
func (b *buildNetworks) Attach(ctx context.Context, spec imagebuild.JobSpec) (imagebuild.JobNetwork, error) {
	b.r.imageBuild.networkMu.Lock()
	defer b.r.imageBuild.networkMu.Unlock()
	job := spec.Digest()
	row, ok, err := b.record(job)
	if err != nil {
		return imagebuild.JobNetwork{}, err
	}
	if !ok {
		view, err := b.r.Engine().Read(ctx, false)
		if err != nil {
			return imagebuild.JobNetwork{}, err
		}
		projection, err := b.r.controlPolicy.ReadProjection(view.State)
		if err != nil {
			return imagebuild.JobNetwork{}, err
		}
		plan, err := imagebuild.PlanNative(spec, b.r.docker.Owner)
		if err != nil {
			return imagebuild.JobNetwork{}, err
		}
		prefix, err := b.pick(job, *projection)
		if err != nil {
			return imagebuild.JobNetwork{}, err
		}
		row = buildNetworkRecord{Schema: 1, Job: job, Tenant: spec.Tenant, Container: plan.Container.Name, Prefix: prefix}
		raw, err := json.Marshal(row)
		if err != nil {
			return imagebuild.JobNetwork{}, err
		}
		if err := b.r.reports.Write(map[string][]byte{row.key(): raw}); err != nil {
			return imagebuild.JobNetwork{}, err
		}
	}
	if err := b.writeResolvConf(row); err != nil {
		return imagebuild.JobNetwork{}, err
	}
	s, err := b.spec(row)
	if err != nil {
		return imagebuild.JobNetwork{}, err
	}
	if err := b.isolate(ctx); err != nil {
		return imagebuild.JobNetwork{}, fmt.Errorf("the isolation of the build network is not applied: %w", err)
	}
	name, err := b.r.network.BuildNetwork(ctx, job, s, reconcile.Apply, b.protected)
	if err != nil {
		return imagebuild.JobNetwork{}, fmt.Errorf("the build network %s cannot be made: %w", row.Prefix, err)
	}
	// What the lists refuse is kept from the first packet on. Without it the
	// build still runs; only a failure then names no address.
	if err := network.WatchBlocked(job, row.address()); err != nil {
		logsub.Warnf(logsub.Network, "build network %s: what it is refused is not kept: %v", row.Prefix, err)
	}
	// The lists have to be in the kernel before the container starts.
	if err := b.r.refreshEgress(ctx); err != nil {
		return imagebuild.JobNetwork{}, fmt.Errorf("the egress lists of the build network cannot be written: %w", err)
	}
	network, _, err := b.Current(spec)
	if err != nil {
		return imagebuild.JobNetwork{}, err
	}
	network.Name = name
	return network, nil
}

// protected confirms that the applied table holds the network about to be
// made.
func (b *buildNetworks) protected(_ context.Context, key string, target reconcile.Resource) error {
	applied := b.r.appliedIsolation()
	s, err := network.DecodeBridge(target.Spec)
	if err != nil || applied == nil {
		return errors.Join(err, reconcile.ErrPending)
	}
	device, err := network.BridgeDeviceName(b.r.owner, key, target.Generation, sha256.Sum256([]byte(target.Spec)))
	if err != nil {
		return err
	}
	for _, bridge := range applied.Bridges {
		if bridge.Device == device && bridge.Managed && len(bridge.Network) == 1 && bridge.Network[0] == s.Pools[0].Prefix {
			return isolationPresent(*applied, network.InspectIsolation)
		}
	}
	return errors.New("the tenant isolation does not hold the build network yet")
}

// sweep releases the networks a crash or a failed create left behind.
func (b *buildNetworks) sweep(ctx context.Context, jobs *imagebuild.NativeJobs) error {
	// The readable records are swept; the others are reported.
	rows, unread := b.r.buildNetworkRecords()
	if len(rows) == 0 {
		return unread
	}
	held := map[[32]byte]string{}
	for _, row := range rows {
		held[row.Job] = row.Container
	}
	released := jobs.ReleaseIdle(ctx, held, func(job [32]byte) error {
		b.r.imageBuild.networkMu.Lock()
		defer b.r.imageBuild.networkMu.Unlock()
		row, ok, err := b.record(job)
		if err != nil || !ok {
			return err
		}
		return b.remove(ctx, row)
	})
	return errors.Join(released, unread)
}

// Release removes the job's network after its container is gone: the
// engine network, the connections it left, the record, then its isolation.
func (b *buildNetworks) Release(ctx context.Context, spec imagebuild.JobSpec) error {
	b.r.imageBuild.networkMu.Lock()
	defer b.r.imageBuild.networkMu.Unlock()
	row, ok, err := b.record(spec.Digest())
	if err != nil || !ok {
		return err
	}
	return b.remove(ctx, row)
}

func (b *buildNetworks) remove(ctx context.Context, row buildNetworkRecord) error {
	s, err := b.spec(row)
	if err != nil {
		return err
	}
	if _, err := b.r.network.BuildNetwork(ctx, row.Job, s, reconcile.Remove, b.protected); err != nil {
		return fmt.Errorf("the build network %s cannot be removed: %w", row.Prefix, err)
	}
	// The next build may get this address: none of these connections may
	// still carry the egress mark then.
	if _, err := network.DropEgressFlows(row.address(), []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}); err != nil {
		return fmt.Errorf("the connections of the build network %s cannot be dropped: %w", row.Prefix, err)
	}
	if err := network.UnwatchBlocked(row.Job); err != nil {
		return fmt.Errorf("the refused destinations of the build network %s cannot be removed: %w", row.Prefix, err)
	}
	b.r.imageBuild.closeResolver(row.Job)
	if err := os.Remove(b.resolvConf(row.Job)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := b.r.reports.Write(map[string][]byte{row.key(): nil}); err != nil {
		return err
	}
	if err := b.isolate(ctx); err != nil {
		logsub.Warnf(logsub.Network, "build network %s is removed, its isolation rows go with the next pass: %v", row.Prefix, err)
	}
	return nil
}

// buildJoin admits the build's own container to the build's own network.
func (b *buildNetworks) join(q network.EngineAdmit) error {
	job, ok := strings.CutPrefix(q.Key, "build/")
	if !ok {
		return errors.New("not a build network")
	}
	rows, unread := b.r.buildNetworkRecords()
	for _, row := range rows {
		if hex.EncodeToString(row.Job[:]) == job && row.Container == strings.TrimPrefix(q.ContainerName, "/") {
			return nil
		}
	}
	return errors.Join(errors.New("only a build's own container joins its network"), unread)
}

func (s *imageBuildState) closeResolver(job [32]byte) {
	s.resolvers.mu.Lock()
	c := s.resolvers.byID[job]
	delete(s.resolvers.byID, job)
	delete(s.resolvers.names, job)
	s.resolvers.mu.Unlock()
	c.close()
}

// serveResolver keeps the resolver of one build network listening.
func (r *Runtime) serveResolver(row buildNetworkRecord, upstreams []netip.AddrPort) {
	s := &r.imageBuild.resolvers
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.byID[row.Job]
	if c == nil {
		if r.egressDomains == nil || len(upstreams) == 0 {
			return
		}
		job := row.Job
		c = &clusterAppResolver{observe: func(source netip.Addr, response *dns.Msg) {
			r.imageBuild.resolvers.remember(job, response)
			r.egressDomains.Observe(source, response)
		}, exchange: services.ExchangeDNSUpstream}
	}
	if !c.set(netip.AddrPortFrom(row.Prefix.Addr().Next(), 53), []netip.Prefix{row.Prefix}, upstreams) {
		c.close()
		delete(s.byID, row.Job)
		return
	}
	if s.byID == nil {
		s.byID = map[[32]byte]*clusterAppResolver{}
	}
	s.byID[row.Job] = c
}

// buildNetworkNames are the engine networks and devices of the build
// networks on record. The network journals do not hold them, so the sweeps
// that remove what no journal names count them as this server's by these.
func (r *Runtime) buildNetworkNames() (networks, devices map[string]bool, err error) {
	rows, err := r.buildNetworkRecords()
	if err != nil {
		return nil, nil, err
	}
	networks, devices = map[string]bool{}, map[string]bool{}
	b := &buildNetworks{r}
	for _, row := range rows {
		s, err := b.spec(row)
		if err != nil {
			return nil, nil, err
		}
		raw, err := json.Marshal(s)
		if err != nil {
			return nil, nil, err
		}
		name, err := b.name(row)
		if err != nil {
			return nil, nil, err
		}
		device, err := network.BridgeDeviceName(r.owner, network.BuildBridgeKey(row.Job), 1, sha256.Sum256(raw))
		if err != nil {
			return nil, nil, err
		}
		networks[name], devices[device] = true, true
	}
	return networks, devices, nil
}

// buildEgressPlans is one plan per build network of this node: the
// tenant's lists (cluster and tenant levels; a build is no app's).
func (r *Runtime) buildEgressPlans(v cluster.View) []egressPlan {
	rows, unread := r.buildNetworkRecords()
	if unread != nil {
		logsub.WarnEvery(logsub.Network, "build-egress", time.Minute, "%v; that build has no way out", unread)
	}
	var out []egressPlan
	for _, row := range rows {
		scope := netpolicy.Scope{Tenant: row.Tenant}
		eff, err := r.controlPolicy.EffectiveEgress(v.State, scope)
		if err != nil {
			logsub.WarnEvery(logsub.Network, "build-egress", time.Minute, "the build network %s of tenant %s has no way out: %v", row.Prefix, row.Tenant, err)
			continue
		}
		var upstreams []netip.AddrPort
		if up, err := r.controlPolicy.EffectiveDNSUpstreams(v.State, scope); err == nil {
			upstreams = up.Resolve(egressHostResolvers())
		}
		r.serveResolver(row, upstreams)
		p := workspacePlan(row.address(), eff, upstreams)
		p.scope = upstreamlog.Source{Tenant: row.Tenant}
		if len(p.source.Allow) != 0 || len(p.domains) != 0 {
			out = append(out, p)
		}
	}
	return out
}

// refreshEgress writes the egress table again with the last cluster app
// address the cluster app pass gave.
func (r *Runtime) refreshEgress(ctx context.Context) error {
	view, err := r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	r.egressMu.Lock()
	defer r.egressMu.Unlock()
	return r.writeEgress(view, r.egressClusterApp)
}

// takeBuildRows removes the build networks' rows (the sealed bridges and
// their prefixes) from s, so that the containment judges the rest without
// them.
func takeBuildRows(s *network.IsolationSpec) []network.IsolationBridge {
	var builds []network.IsolationBridge
	s.Bridges = slices.DeleteFunc(s.Bridges, func(b network.IsolationBridge) bool {
		if !b.Sealed {
			return false
		}
		builds = append(builds, b)
		return true
	})
	for _, b := range builds {
		s.Prefixes = slices.DeleteFunc(s.Prefixes, func(p network.TenantPrefix) bool {
			return p.Tenant == b.Tenant && slices.Contains(b.Network, p.Prefix)
		})
	}
	return builds
}

// addBuildRows adds each build network's rows to s on its own: one the
// isolation cannot take is left out and reported, and nothing else is.
func addBuildRows(s network.IsolationSpec, builds []network.IsolationBridge) (network.IsolationSpec, []network.IsolationFault) {
	var faults []network.IsolationFault
	for _, b := range builds {
		next := s
		next.Prefixes, next.Bridges = slices.Clone(s.Prefixes), append(slices.Clone(s.Bridges), b)
		for _, prefix := range b.Network {
			next.Prefixes = append(next.Prefixes, network.TenantPrefix{Tenant: b.Tenant, Prefix: prefix})
		}
		normalized, err := network.NormalizeIsolation(next)
		if err != nil {
			faults = append(faults, network.IsolationFault{Tenant: b.Tenant, Err: fmt.Errorf("the network of a build is left out: %w", err)})
			continue
		}
		s = normalized
	}
	return s, faults
}
