// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

// engineStartWait is how long sfcd's start waits for an engine that is not up:
// after a package upgrade both restart at once, and the engine reads its
// stored state before it serves.
const engineStartWait = 2 * time.Minute

func (r *Runtime) openModules(c config.Node, peers map[sfcp.Identity]sfcp.Peer) error {
	var err error

	r.nodeRoots, err = nodestorage.OpenRoots(filepath.Join(c.Node.StateDir, "storage", "roots.db"), r.controlPolicy.Cluster, c.Node.ID, r.Identity.Private)
	if err != nil {
		return err
	}

	reports, err := storage.Open(filepath.Join(c.Node.StateDir, "control", "observations.db"))
	if err != nil {
		return err
	}
	// A rotated identity's store is filled from its predecessor's before anything
	// else can read it (see store_copy.go).
	if err = r.copyFromPredecessor(reports); err != nil {
		_ = reports.Close()
		return err
	}
	r.reports = reports
	r.receipts = live.NewReceipts(reports)

	events, openErr := eventlog.Open(r.reports, r.controlPolicy.Cluster, c.Node.ID, r.Identity)
	if openErr == nil {
		node := c.Node.ID
		events.Notify(func(rec eventlog.Record) {
			r.bus.Publish(eventbus.Event{Topic: eventbus.TopicReport, Kind: eventbus.KindDiagnostic, Node: node, Tenant: rec.Event.Target.Tenant, App: rec.Event.Target.App, Changed: true})
		})
	}
	r.mu.Lock()
	r.events = events
	r.eventError = openErr
	r.logins, _ = loginlog.Open(r.reports, c.Node.ID)
	r.mu.Unlock()
	r.openUpstreamDNSLog(c.Node.ID)
	if err = r.openCheckerSources(); err != nil {
		return err
	}

	rows, err := r.reports.Scan("node/")
	if err != nil {
		return err
	}
	for key, b := range rows {
		var report workload.Report
		if err = json.Unmarshal(b, &report); err != nil {
			return err
		}
		if _, err = workload.DecodeReport(b); err != nil {
			return err
		}
		if key != "node/"+report.Node.ID {
			return errors.New("stored report owner mismatch")
		}
		if _, known := r.policy.Owners[report.Node.ID]; !known {
			return errors.New("stored report owner is not approved")
		}
	}
	if c.Modules["workload"].Enabled && !c.Modules["network"].Enabled {
		return errors.New("workload requires network")
	}
	if m := c.Modules["network"]; m.Enabled {
		var local config.NetworkLocal
		if err = m.Decode(&local); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.ctx, engineStartWait)
		r.docker, err = engine.OpenWait(ctx, c.EngineEndpoint(), r.owner)
		cancel()
		if err != nil {
			return fmt.Errorf("network module engine %s: %w", c.EngineEndpoint(), err)
		}
		// Every image the engine pulls is read by sfcd under a ticket
		// (purpose 37); the engine reaches no registry itself.
		r.docker.Images, r.docker.Anonymous = r.engineImages, c.AnonymousImages
		// In-place container updates (purpose 41) go over the engine session.
		r.docker.BootID = sfcdBoot
		r.docker.Session = func() (*sfcp.EngineSession, bool) {
			if r.Mesh == nil {
				return nil, false
			}
			return r.Mesh.Engine()
		}

		r.network, err = network.OpenManagerWithAdmission(filepath.Join(c.Node.StateDir, "network", "journal.db"), r.docker, r.networkConsumerBudget, r.networkBridgeProtection)

		if err != nil {
			return err
		}
		// Answers for the engine's sfc network driver: the Bridge driver
		// registers each create with it, and the engine asks it at every
		// step (purpose 36).
		r.engineNetwork = &network.EngineHooks{Owner: r.owner, Admit: r.engineNetworkAdmit, LocalOwner: r.localEngineOwner}
		r.network.UseEngineHooks(r.engineNetwork)
		old, err := r.openOldNetworks()
		if err != nil {
			return err
		}
		r.network.UseOldNetworks(old)
		r.tunnel, err = openTunnelRuntime(r, filepath.Join(c.Node.StateDir, "network", "tunnel.db"))
		if err != nil {
			return err
		}
	}
	if c.Modules["workload"].Enabled {
		r.nativeVolumes, err = volumes.OpenNative(filepath.Join(c.Node.StateDir, "workload", "volumes.db"), r.docker)
		if err != nil {
			return err
		}
		r.nativeVolumes.SetAdopted(r.adoptedNative)
		r.fixedVolumes, err = volumes.OpenFixed(filepath.Join(c.Node.StateDir, "workload", "fixed", "journal.db"), r.docker, r.nodeRoots, r.controlPolicy.Cluster, c.Node.ID, r.Identity.Private, r.fixedRootAuthority)
		if err != nil {
			return err
		}
		if err = r.nativeVolumes.AttachFixed(r.fixedVolumes); err != nil {
			return err
		}
		r.activations, err = volumes.OpenActivations(filepath.Join(c.Node.StateDir, "workload", "activations.db"), r.nativeVolumes, r.docker, r.controlPolicy.Cluster, r.Identity.Public, r.appVolumePermit)
		if err != nil {
			return err
		}
		if err = r.openSharedVolumes(c.Node.StateDir); err != nil {
			return err
		}
		if err = r.openVolumeBackups(c.Node.StateDir); err != nil {
			return err
		}
		store, e := r.appProjectionStore()
		if e != nil {
			return e
		}
		r.workload, err = workload.OpenManagerWithImageAuthority(filepath.Join(c.Node.StateDir, "workload", "journal.db"), r.docker, r.network, store, r.activations, r.appTaskAuthority, r.appTaskImageAuthority)
		if err == nil && r.logs != nil {
			r.workload.SetLogs(r.logs)
		}

		if err != nil {
			return err
		}
		// sfev.sock directories share the inputs tmpfs mounted above.
		if err = r.workload.AttachSecretSockets(filepath.Join(r.nativeRoot, filepath.FromSlash(bootstrap.InputMemoryDir), "sfev")); err != nil {
			return err
		}
		if err = r.workload.AttachSecretSocketValues(r.secretSocketLogValues); err != nil {
			return err
		}
		// node.yaml containers.root is the last word on root mode here.
		if err = r.workload.AttachRootPolicy(r.rootPolicy.RootAllowed); err != nil {
			return err
		}
		if err = r.workload.AttachSoftMemory(r.softMemoryLimits); err != nil {
			return err
		}
		if r.remoteMounts != nil {
			if err = r.workload.AttachRemoteVolumes(r.remoteMounts); err != nil {
				return err
			}
		}
	}
	if err = r.openImageBuild(); err != nil {
		return err
	}
	if err = r.openClusterApps(c); err != nil {
		return err
	}
	if r.network != nil {
		r.dnsPath = filepath.Join(c.Node.StateDir, "network", "dns.db")
		if _, e := os.Stat(r.dnsPath); e == nil {
			if err = r.openAppDNS(); err != nil {
				return err
			}
		} else if !os.IsNotExist(e) {
			return e
		}
	}
	if m := c.Modules["ingress"]; m.Enabled {
		var local config.IngressLocal
		if err = m.Decode(&local); err != nil {
			return err
		}
		if r.network == nil {
			return errors.New("ingress requires network")
		}
		r.ingress, err = ingress.Open(r.ctx, filepath.Join(c.Node.StateDir, "ingress", "runtime.db"), ingressDependencies{r})
		if err != nil {
			return err
		}
		if err = r.ingress.SetLimits(local.Limits); err != nil {
			return err
		}
		r.Mesh.SetIngressStreams(local.Limits.OrdinaryStreams, local.Limits.RealtimeStreams)
		r.ingress.SetNodeEnroll(r.serveNodeEnroll)
		r.ingress.SetNodeBind(c.BindAddress())
		var addresses []netip.Addr
		for _, peer := range peers {
			host, _, e := net.SplitHostPort(peer.Endpoint)
			if e == nil {
				if address, e := netip.ParseAddr(host); e == nil {
					addresses = append(addresses, address)
				}
			}
		}
		if err = r.ingress.ConfigureGateways(local.Gateways, addresses); err != nil {
			return err
		}
		r.ingress.SetCertificateSource(r.ingressCertificates)
		r.ingress.SetLocalCertificateSource(r.ingressLocalCertificates)
		r.ingress.SetBackendCertificateSource(r.ingressBackendCertificates)
		r.ingress.SetLocalBackendCertificateSource(r.ingressLocalBackendCertificates)
		r.ingress.SetEventSink(r.ingressEvent)
	}
	if !r.historicalOwner {
		if err = r.Mesh.OnReport(func(ctx context.Context, s *sfcp.Session, kind uint8, b []byte) error {
			r.life.RLock()
			defer r.life.RUnlock()
			if r.closed {
				return errors.New("node is closing")
			}
			switch kind {
			case sfcp.KindEventBatch:
				return r.storeEventBatch(ctx, s.Peer().Key, b)
			case sfcp.KindAppRenewal:
				return r.receiveAppRenewal(ctx, s, b)
			case sfcp.KindHoldSync:
				return r.receiveHoldSync(ctx, s, b)
			case sfcp.KindReachReport:
				return r.Mesh.AcceptReach(s, b)
			case sfcp.KindTransitLoad:
				return r.Mesh.AcceptTransitLoad(s, b)
			}
			return sfcp.ErrFrame
		}); err != nil {
			return err
		}
	}

	if err = r.openRegistryOwners(); err != nil {
		return err
	}

	r.moduleWake = make(chan struct{}, 1)
	if r.installation != nil && len(r.installation.record.Root.Keys) > 0 {
		r.moduleStart = func() error { return r.startModuleLoops(c, peers) }
		return nil
	}
	return r.startModuleLoops(c, peers)
}
func (r *Runtime) startModuleLoops(c config.Node, peers map[sfcp.Identity]sfcp.Peer) error {
	r.startImageBuild()
	// A retained earlier identity shares the current owner's transport and
	// has no VPN of its own: the data path belongs to the current owner only.
	if !r.historicalOwner && !r.holdsOff("worker:vpn") {
		n := newVPNNode(r, r.vpnAnchors())
		if err := n.attach(); err != nil {
			return err
		}
		r.vpnData.Store(n)
	}
	if err := r.startVPNService(c.Node.ManagementSocket); err != nil {
		return err
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.moduleLoop() }()
	r.startVolumeBackups()
	if !r.historicalOwner {
		if !r.holdsOff("worker:managed-observation") {
			r.wg.Add(1)
			go func() { defer r.wg.Done(); r.managedObservationLoop() }()
		}
		r.managedEventLoop()
	}
	return nil
}

// moduleLoop runs the reconciliation steps on wait.Loop (module-event-loop.md
// E2): a step runs when the committed objects changed, on a wake, on its
// engine, peer or leader reasons, at its own deadline or drift, or at the
// safety pass. Idle, nothing runs but deadlines and drift; before E2 every
// step ran every 2 seconds.
func (r *Runtime) moduleLoop() {
	loop := r.moduleStepLoop()
	r.addWaitLoop(loop)
	go func() {
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-r.moduleWake:
				r.waits.Notify(wait.Wake, wakeModulesKey)
			}
		}
	}()
	loop.Run(r.ctx)
}

// wakeModulesKey is the Wake key of wakeModules; wakeRouteGates is sent
// when a new route gate appears (route_gate.go).
const (
	wakeModulesKey = "modules"
	wakeRouteGates = "route-gates"
	// wakeImageAnswers: a report changed a server's image answers.
	wakeImageAnswers = "image-answers"
)

// Module step drift (module-event-loop.md 4, 9.1). managedEvery bounds the
// managed step: an owner renews an unchanged observation within half the
// leader's 30s window (app_renewal.go), so the step runs at least every 10s.
const (
	moduleDrift      = time.Minute
	lifecycleDrift   = 15 * time.Second
	managedEvery     = 10 * time.Second
	retirementsEvery = 2 * time.Second
)

// moduleStep is one row of the module step table.
type moduleStep struct {
	name string
	// on adds reasons to the common ones (raft-objects, wake, leader).
	on []wait.Source
	// books, when set, replaces the raft-objects wake: the step wakes only
	// when one of these books (the key or any record under it) moves
	// (module-event-loop.md E3). Every committed key the step reads must lie
	// in one; TestMain checks that over every test of the package. A step
	// that reads the whole tree, or whose reads no test covers well, keeps
	// raft-objects.
	books []string
	// engineDrift steps follow this node's containers through engine
	// events; their drift only catches a missed event. A drift-only run is
	// skipped when the engine's feed head shows none was missed (EN1).
	engineDrift bool
	drift       time.Duration
	// gated steps wait while ingress blocks are not applied: before E2 a
	// blocks failure ended the pass before them.
	gated bool
	run   func(ctx context.Context) (wait.Result, error)
}

// moduleStepLoop builds the step table in the order reconcileModules ran it.
func (r *Runtime) moduleStepLoop() *wait.Loop {
	view := func(ctx context.Context) (cluster.View, error) { return r.Engine().Read(ctx, false) }
	plain := func(f func(context.Context, cluster.View) error) func(context.Context) (wait.Result, error) {
		return func(ctx context.Context) (wait.Result, error) {
			v, err := view(ctx)
			if err != nil {
				return wait.Result{}, err
			}
			return wait.Result{}, f(ctx, v)
		}
	}
	engine := []wait.Source{wait.On(wait.Engine)}
	peers := []wait.Source{wait.On(wait.Contact)}
	var blocks struct {
		sync.Mutex
		err error
	}
	steps := []moduleStep{
		// Every time check outside the FSM reads access.ClockSkew(): keep it
		// at the committed window (devel/design/clock-skew.md).
		{name: "clock-skew", books: []string{control.CatalogKey}, drift: moduleDrift, run: plain(func(_ context.Context, v cluster.View) error {
			access.SetProcessClockSkew(r.controlPolicy.ClockSkew(v.State))
			return nil
		})},
		{name: "certificates", books: []string{control.CertRecordsKey, control.MembersKey, control.CatalogKey}, drift: moduleDrift, run: plain(r.reconcileCertificates)},
		{name: "certificate-bodies", books: []string{control.CertRecordsKey, control.MembersKey, control.CatalogKey}, on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileCertificateBodies)},
		{name: "ingress-blocks", drift: moduleDrift, run: func(ctx context.Context) (wait.Result, error) {
			v, err := view(ctx)
			if err == nil {
				err = r.applyIngressBlocks(ctx, v)
			}
			blocks.Lock()
			blocks.err = err
			blocks.Unlock()
			return wait.Result{}, err
		}},
		{name: "checker-preparation", drift: moduleDrift, gated: true, run: plain(func(_ context.Context, v cluster.View) error {
			r.cancelStaleCheckerPreparation(v)
			return nil
		})},
		{name: "route-gates", on: []wait.Source{wait.On(wait.Wake, wakeRouteGates)}, drift: moduleDrift, gated: true, run: func(ctx context.Context) (wait.Result, error) {
			v, err := view(ctx)
			if err != nil {
				return wait.Result{}, err
			}
			err = r.refreshExistingRouteGates(v)
			return wait.Result{Next: r.routeGatesDue(time.Now())}, err
		}},
		{name: "image-build-artifacts", books: imageBuildBooks, drift: moduleDrift, gated: true, run: plain(r.reconcileImageBuildArtifacts)},
		{name: "image-build-drafts", books: imageBuildBooks, drift: moduleDrift, gated: true, run: plain(r.reconcileImageBuildDraftFiles)},
		{name: "node-disks", drift: moduleDrift, gated: true, run: plain(func(ctx context.Context, _ cluster.View) error { return r.reconcileNodeDisks(ctx) })},
		{name: "node-firewall", drift: moduleDrift, gated: true, run: plain(r.reconcileNodeFirewall)},
		{name: "dns-upstream-log", books: []string{control.DNSUpstreamsKey}, drift: moduleDrift, gated: true, run: plain(func(_ context.Context, v cluster.View) error { return r.reconcileUpstreamDNSLog(v) })},
		{name: "root-containers", on: engine, engineDrift: true, drift: moduleDrift, gated: true, run: plain(r.reconcileRootContainers)},
		{name: "node-storage", drift: moduleDrift, gated: true, run: plain(r.reconcileNodeStorage)},
		// The grant table is its own step, before the managed pass and apart from
		// it: no other step's error can keep it from being refreshed, and a
		// table that stops refreshing denies every placed gateway after 30s
		// (ingress_grant.go). Not gated: it reads committed state only.
		// Contact is an input: the table follows ClusterFeatures, which a
		// peer's contact changes.
		{name: "ingress-grants", on: peers, drift: managedEvery, run: plain(r.reconcileBackendGrants)},
		{name: "managed", on: append(append([]wait.Source{wait.On(wait.Wake, wakeImageAnswers)}, engine...), peers...), gated: true, run: func(ctx context.Context) (wait.Result, error) {
			next := wait.Result{Next: time.Now().Add(managedEvery)}
			v, err := view(ctx)
			if err != nil {
				return next, err
			}
			return next, r.reconcileManaged(v)
		}},
		{name: "system-network", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileSystemNetwork)},
		{name: "bridge-closures", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileBridgeClosures)},
		{name: "network-leaves", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileNetworkLeaves)},
		{name: "cluster-apps", on: engine, engineDrift: true, drift: moduleDrift, gated: true, run: plain(r.reconcileClusterApps)},
		{name: "cluster-app-ingress", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileClusterAppIngress)},
		{name: "transit-policy", books: []string{control.TransitPermitsKey, control.MembersKey, control.ResourcesKey, control.CatalogKey, state.FeaturesUsedKey}, drift: moduleDrift, gated: true, run: plain(r.reconcileTransitPolicy)},
		{name: "role-budget", books: []string{control.TransitPermitsKey, control.ResourcesKey, control.MembersKey, control.CatalogKey, state.FeaturesUsedKey}, drift: moduleDrift, gated: true, run: plain(r.reconcileRoleBudget)},
		{name: "cluster-images", drift: moduleDrift, gated: true, run: plain(r.reconcileClusterImages)},
		{name: "registries", on: engine, engineDrift: true, drift: moduleDrift, gated: true, run: plain(r.reconcileRegistries)},
		{name: "registry-routes", drift: moduleDrift, gated: true, run: plain(func(_ context.Context, v cluster.View) error { return r.reconcileRegistryRoutes(v) })},
		{name: "ingress-tree", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileIngressTree)},
		{name: "ingress-tree-auto", drift: moduleDrift, gated: true, run: plain(r.reconcileIngressTreeAuto)},
		{name: "ingress-routable-advance", on: peers, drift: moduleDrift, gated: true, run: plain(r.reconcileIngressRoutableAdvance)},
		{name: "external-registry-readers", drift: moduleDrift, gated: true, run: plain(r.reconcileExternalRegistryReaders)},
		{name: "checker-cache", books: []string{control.LifecycleKey, control.CatalogKey, control.MembersKey}, drift: moduleDrift, gated: true, run: func(context.Context) (wait.Result, error) {
			err := r.collectCheckerCache()
			return wait.Result{Next: r.checkers.cacheNext}, err
		}},
		{name: "node-lifecycle", on: peers, drift: lifecycleDrift, gated: true, run: func(ctx context.Context) (wait.Result, error) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			v, err := view(ctx)
			if err != nil {
				return wait.Result{}, err
			}
			return wait.Result{}, r.reconcileNodeLifecycle(ctx, v)
		}},
		{name: "tenant-retirements", drift: moduleDrift, gated: true, run: func(ctx context.Context) (wait.Result, error) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			v, err := view(ctx)
			if err != nil {
				return wait.Result{}, err
			}
			err = r.reconcileTenantRetirements(ctx, v)
			var res wait.Result
			if r.tenantRetirementPending(v.State) {
				// A retirement in progress is followed closely, as before E2.
				res.Next = time.Now().Add(retirementsEvery)
			}
			return res, err
		}},
	}
	watch := newPassWatch(nil, nil)
	errs := &moduleErrors{steps: make([]error, len(steps))}
	loop := &wait.Loop{Name: "modules", Hub: r.waits, Problem: func(step string, err error) {
		// The step name is the entry name; drop the passStep prefix.
		var s *stepError
		if errors.As(err, &s) && s.name == step {
			err = s.err
		}
		r.problems.observe(logsub.Engine, "modules", step, err)
	}}
	for i, s := range steps {
		if r.holdsOff("step:" + s.name) {
			continue
		}
		on := append([]wait.Source{wait.On(wait.Wake, wakeRaftObjects, wakeModulesKey), wait.On(wait.Leader)}, s.on...)
		if s.books != nil {
			on = append([]wait.Source{wait.On(wait.Wake, wakeModulesKey), wait.On(wait.Books, bookWakeKeys(s.books)...), wait.On(wait.Leader)}, s.on...)
		}
		run := s.run
		gated := s.gated
		engineDrift := s.engineDrift
		loop.Steps = append(loop.Steps, wait.Step{Name: s.name, On: on, Drift: s.drift, Run: func(ctx context.Context) (wait.Result, error) {
			if gated {
				blocks.Lock()
				held := blocks.err
				blocks.Unlock()
				if held != nil {
					// Look again shortly; the blocks step backs off on its own.
					// The step's last real error stays in the module error.
					return wait.Result{Next: time.Now().Add(blocksHeldRecheck)}, nil
				}
			}
			// Only a run whose one reason is the drift: never the first
			// pass, a safety pass, an engine reconnect or any event. Nor a
			// step whose last run failed: the drift pass is its retry.
			if engineDrift && r.skipEngineDrift(ctx, steps[i].name) {
				return wait.Result{Skipped: true}, nil
			}
			watch.enter(steps[i].name)
			var res wait.Result
			var err error
			runModuleStep(steps[i].name, func() { res, err = run(ctx) })
			watch.enter("")
			err = passStep(steps[i].name, err)
			errs.set(i, err)
			return res, err
		}})
	}
	loop.AfterPass = func() {
		err := errs.joined()
		r.mu.Lock()
		r.setModuleErrorLocked(err, time.Now())
		r.mu.Unlock()
	}
	go func() {
		<-r.ctx.Done()
		watch.done()
	}()
	return loop
}

// routeGatesDue is when the route gates must be published again: a gate
// view ends routeFlowPermitDuration after it is published, so with any gate
// the step runs again at half of that. With none it has no deadline.
func (r *Runtime) routeGatesDue(now time.Time) time.Time {
	r.routes.mu.Lock()
	defer r.routes.mu.Unlock()
	if len(r.routes.gates) == 0 {
		return time.Time{}
	}
	return now.Add(routeFlowPermitDuration / 2)
}

// blocksHeldRecheck is how soon a step held by ingress blocks looks again.
const blocksHeldRecheck = 2 * time.Second

// moduleErrors is each step's last error, joined in step order for the
// module error (failedSteps) and the pass problem log. The lifecycle step
// goes first: the joined text is cut when logged, and a stuck isolation
// must not hide behind other steps' errors.
type moduleErrors struct {
	mu    sync.Mutex
	steps []error
}

func (e *moduleErrors) set(i int, err error) {
	e.mu.Lock()
	e.steps[i] = err
	e.mu.Unlock()
}

func (e *moduleErrors) joined() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var first, rest []error
	for _, err := range e.steps {
		var s *stepError
		if errors.As(err, &s) && s.name == "node-lifecycle" {
			first = append(first, err)
		} else if err != nil {
			rest = append(rest, err)
		}
	}
	return errors.Join(append(first, rest...)...)
}

// wakeModules asks for a reconciliation pass now, as an engine event (a
// container that died or was OOM-killed) does, instead of at the next tick.
func (r *Runtime) wakeModules() {
	select {
	case r.moduleWake <- struct{}{}:
	default:
	}
}

// A completed pass can publish its own observations. Coalesce those notices
// until the next poll instead of treating them (or a tick accumulated during
// a slow pass) as another immediate full reconciliation. The caller then
// reads the latest view and subscription, so changes during this wait remain
// visible. An idle loop still wakes promptly for an external change.
func waitModulePass(ctx context.Context, changed <-chan struct{}, reconciled bool, interval time.Duration) bool {
	ok, _ := waitModulePassOrWake(ctx, changed, nil, reconciled, interval)
	return ok
}

// waitModulePassOrWake is waitModulePass that also returns early on wake and
// says so, so the caller reconciles even when the Raft index did not move.
func waitModulePassOrWake(ctx context.Context, changed, wake <-chan struct{}, reconciled bool, interval time.Duration) (ok, woken bool) {
	if reconciled {
		changed = nil
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, false
	case <-timer.C:
		return ctx.Err() == nil, false
	case <-changed:
		return ctx.Err() == nil, false
	case <-wake:
		return ctx.Err() == nil, true
	}
}

// passStep names the reconciliation step a failure came from, so the daemon
// log says which owner refused (an unnamed isolation error hid #652).
// errors.Is and errors.As still reach the cause.
func passStep(name string, err error) error {
	if err == nil {
		return nil
	}
	return &stepError{name: name, err: err}
}

type stepError struct {
	name string
	err  error
}

func (e *stepError) Error() string { return e.name + ": " + e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

// failedSteps lists the step names in err (joined pass errors), in order,
// without duplicates. Only names leave the server; the text stays in the log.
func failedSteps(err error) []string {
	var out []string
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case nil:
		case *stepError:
			if !slices.Contains(out, e.name) {
				out = append(out, e.name)
			}
		case interface{ Unwrap() []error }:
			for _, x := range e.Unwrap() {
				walk(x)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return out
}

// setModuleErrorLocked records the module error and when the current
// failing stretch began. r.mu is held.
func (r *Runtime) setModuleErrorLocked(err error, now time.Time) {
	r.moduleError = err
	switch {
	case err == nil:
		r.moduleErrorSince = time.Time{}
	case r.moduleErrorSince.IsZero():
		r.moduleErrorSince = now
	}
}

// passWatch logs a reconciliation stage that runs longer than a minute, and
// again every minute while it stays there. A pass stuck in one stage would
// otherwise leave the daemon log silent while app steps wait forever.
//
// It also records each stage's time and the pass reasons for topic waits
// (module-event-loop.md E1). rec may be nil.
type passWatch struct {
	mu    sync.Mutex
	name  string
	since time.Time
	stop  chan struct{}
	rec   *wait.Record
	why   []string
	err   error // the current stage's error, set by fail
}

func newPassWatch(rec *wait.Record, why []string) *passWatch {
	w := &passWatch{since: time.Now(), stop: make(chan struct{}), rec: rec, why: why}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		dumped := false
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
				w.mu.Lock()
				name, since := w.name, w.since
				w.mu.Unlock()
				if elapsed := time.Since(since); name != "" && elapsed >= time.Minute {
					logsub.Infof(logsub.Engine, "reconciliation pass still in stage %s after %s", name, elapsed.Round(time.Second))
					if elapsed >= 3*time.Minute && !dumped {
						// Stacks name code locations only, never values.
						dumped = true
						buf := make([]byte, 1<<20)
						logsub.Warnf(logsub.Engine, "reconciliation pass stuck in stage %s; goroutines:\n%s", name, buf[:runtime.Stack(buf, true)])
					}
				}
			}
		}
	}()
	return w
}

func (w *passWatch) enter(name string) {
	now := time.Now()
	w.mu.Lock()
	w.finishLocked(now)
	w.name, w.since, w.err = name, now, nil
	w.mu.Unlock()
}

// fail notes the current stage's error (err may be nil) and returns it.
func (w *passWatch) fail(err error) error {
	w.mu.Lock()
	w.err = err
	w.mu.Unlock()
	return err
}

func (w *passWatch) finishLocked(now time.Time) {
	if w.rec != nil && w.name != "" {
		w.rec.Ran(w.name, w.why, w.since, now.Sub(w.since), w.err)
	}
}

func (w *passWatch) done() {
	w.mu.Lock()
	w.finishLocked(time.Now())
	w.name = ""
	w.mu.Unlock()
	close(w.stop)
}

func settled(r reconcile.Record) bool {
	return r.State.Pending == nil && r.State.Applied == r.State.Desired.Resource && !r.State.Stopped
}

// waitedPeers lists the servers err waits for (sfcp.PeerUnreachableError,
// valid names only, in order, without duplicates); only is true when every
// failure in err is such a wait, so one stopped server does not show every
// other server as failing.
func waitedPeers(err error) (peers []string, only bool) {
	only = err != nil
	var walk func(error)
	walk = func(err error) {
		var unreachable *sfcp.PeerUnreachableError
		switch e := err.(type) {
		case nil:
		case interface{ Unwrap() []error }:
			for _, x := range e.Unwrap() {
				walk(x)
			}
		case *tunnelPeerWait:
			// A TUN path that time alone opens waits for that server only.
			if !e.transient() || !lifecycle.ValidID(e.node) {
				only = false
				return
			}
			if !slices.Contains(peers, e.node) {
				peers = append(peers, e.node)
			}
		default:
			if errors.As(err, &unreachable) && lifecycle.ValidID(unreachable.Peer) {
				if !slices.Contains(peers, unreachable.Peer) {
					peers = append(peers, unreachable.Peer)
				}
				return
			}
			if u, ok := err.(interface{ Unwrap() error }); ok && u.Unwrap() != nil {
				walk(u.Unwrap())
				return
			}
			only = false
		}
	}
	walk(err)
	return peers, only && len(peers) > 0
}

// Receipts is this node's live receipt store, nil before the modules open.
func (r *Runtime) Receipts() *live.Receipts { return r.receipts }
