// SPDX-License-Identifier: Apache-2.0

// Package app wires runtime owners; executable command handling stays in cmd.
package app

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/desired"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/logstore"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/servicecall"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/volumeshare"
	"github.com/jay94ks/seafield/internal/volumeshare/remote"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/jay94ks/seafield/internal/webd"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
)

type Runtime struct {
	// holdPrepare is set by HoldPrepare, in tests only.
	holdPrepare atomic.Pointer[func(deployment.Execution, deployment.Step) bool]
	// afterSeq is a test hook: called in deliverBackend once its Seq is taken.
	afterSeq  func(k liveSentKey)
	startWake atomic.Uint64 // the next wakeAt that is set
	// ingressListSilent is why ingress-list last missed a node, for logging
	// changes only (ingress_list.go).
	ingressListSilent sync.Map
	// refuseProgress is nil outside tests: it answers an app progress
	// report with a refusal instead of sending it.
	refuseProgress func(control.AppProgress) error
	// views is nil outside tests: what the teardown waits read.
	views teardownViews
	// profileDir is <state>/profiles: the automatic memory profiles and the
	// heap profile of each diagnostics read (memory_profiles.go).
	profileDir string
	// daemonMemory is the last sync of the daemon slice's bound (daemon_memory.go).
	daemonMemory atomic.Pointer[DaemonMemory]
	// sliceBudget is the last log line about the workloads slice's budget.
	sliceBudget atomic.Pointer[string]
	vps         vpsState // vps_state.go
	// restore is the values being written again after a reboot.
	restore inputRestore
	// engineImages holds the pull tickets purpose 37 answers from.
	engineImages     *engine.ImageTickets
	serviceCallLimit servicecall.Limiter
	cdProbeLimit     servicecall.Limiter
	serviceCAs       map[string]*x509.CertPool
	moduleStart      func() error
	parentRuntime    *Runtime
	nativeRoot       string
	certStamps       certStamps       // loads of a host that cannot have changed (certificate_stamps.go)
	livePool         ingress.LivePool // live ingress backends (live_pool.go)
	grants           backendGrants    // what placed gateways may connect to (ingress_grant.go)
	grantsHold       atomic.Int64     // HoldGrants
	// forwards are the backend connections forwarded for gateways.
	forwards forwardSet
	// ingressBlocksFailed is the last result of the ingress-blocks step.
	ingressBlocksFailed atomic.Bool
	liveBackends        liveBackends
	dnsShortNames       featureProbe // feature dns-short-name, checked at most every few seconds
	controlIdentity     *identity.Identity
	historicalOwner     bool
	// foreignDevicesSwept: this process removed the idle sfc devices of
	// earlier identities once (sweepForeignDevices).
	foreignDevicesSwept   bool
	nativeOwnerMu         sync.RWMutex
	nativeOwners          []*Runtime
	identityRestart       chan struct{}
	identityRestartOnce   sync.Once
	lifecycleWaitMu       sync.Mutex
	lifecycleWait         map[string]lifecycle.Activity
	imageCacheJob         nodeJob
	tunnelJob             nodeJob
	compactJob            nodeJob
	deployImageJob        nodeJob // deploy_images.go
	deployImageStall      deployImageStall
	imageTags             *imageTagCopies
	engineEvents          *engine.EventsConsumer
	ooms                  oomTimes                       // node_engine.go
	nodeFile              atomic.Pointer[string]         // node_engine.go: node.yaml of this server
	engineRestarts        engineRestart                  // node_engine_change.go
	engineFeed            atomic.Pointer[engineFeedMark] // EN1, engine_quiet.go
	waits                 *wait.Hub                      // waits.go
	waitLoopsMu           sync.Mutex
	waitLoops             []waitStatus
	problems              problems      // problems.go: failing loop steps
	permitDenials         permitDenials // permit_denials.go: leader-side permit denials per state index
	engineFollowMu        sync.Mutex
	engineStoppedMu       sync.Mutex
	pausedNatives         atomic.Pointer[map[string]bool]
	simulatedBoot         atomic.Pointer[string]
	pausedTasks           atomic.Pointer[map[string]bool]
	pauseStopBusy         atomic.Bool
	engineStopped         *engineStoppedLog // containers the engine stopped (engine_stopped.go)
	webPresence           webd.Presence     // this server's sfwd (web_daemon_lease.go)
	webPresenceOn         sync.Once
	webGone               webGone       // web_writer.go
	webDaemonRetry        time.Duration // tests shorten it
	startTriesMu          sync.Mutex
	startTries            *startTries // tries of containers the engine stopped (start_tries.go)
	shortStartTimes       atomic.Pointer[startTimes]
	exitedStays           map[string]string // why each exited app Task stays stopped, as last logged (app_task_policy.go)
	engineStopListDir     string            // node state dir where sfcd engine-stop leaves its list
	logPages              containerops.ReadPages
	observationMu         sync.Mutex
	decodedObservations   decodedObservations // stored node reports decoded once per change
	observationCPU        observability.CPUCounter
	observationCPUAt      time.Time // when observationCPU was read
	observationCPUUsed    *uint64   // the usage last reported from it
	observationCPUSteal   *uint64   // and the steal reported with it
	observationContainers map[string]observedContainerCPU
	Identity              *identity.Identity
	Mesh                  *sfcp.Transport
	engine                *cluster.Engine
	mu                    sync.RWMutex
	closeOnce             sync.Once
	closeErr              error
	ctx                   context.Context
	cancel                context.CancelFunc
	wg                    sync.WaitGroup
	life                  sync.RWMutex
	closed                bool
	policy                desired.Policy
	controlPolicy         control.Policy
	owner                 string
	identityLive          atomic.Bool // the engine event feed is connected (engine_identity.go)
	identityMu            sync.Mutex  // orders the feed state against managers opening
	docker                *engine.Client
	engineSilent          bool     // the engine did not answer the last observation round; under observationMu
	prefetched            sync.Map // Z3 images tried before a stop (prefetchPlannedImage)
	imageWaves            imageWaves
	network               *network.Manager
	engineNetwork         *network.EngineHooks // answers the engine's sfc network driver (purpose 36)
	dns                   *services.DNSOwner
	exitConnects          exitConnects
	exitAskOnce           sync.Once
	exitAsks              *exitAsker
	// exitAskHook replaces askExit in tests.
	exitAskHook func(context.Context, string, uint64, uint64, contract.ExitFacts) (exitAnswer, bool)
	dnsMu       sync.RWMutex
	dnsPolicies dnsPolicyCache
	// dnsNothingToProject is the last state with no managed DNS report to send;
	// only networkDNSLoop uses it.
	dnsNothingToProject    dnsProjected
	dnsServing             dnsPolicyCache
	dnsPath                string
	tunnel                 *tunnelRuntime
	networkEnabled         bool
	workload               *workload.Manager
	ingress                *ingress.Manager
	ingressTree            ingressTreeRun
	transit                transitState
	registry               registryOwner        // registry_owner.go
	images                 clusterImages        // cluster_images.go
	imageBuild             imageBuildState      // image_build_state.go
	imageUseMu             sync.Mutex           // recipe resolution/publication versus cache removal
	appPendingSince        map[string]time.Time // app_workload.go appPendingQuiet; under imageUseMu
	externalReaderMu       sync.Mutex
	externalReaders        map[string]*externalReaderSlot
	reports                *storage.DB
	events                 *eventlog.Store
	logins                 *loginlog.Store
	upstreamLog            *upstreamlog.Store
	dnsNotice              *dnsNoticer
	dnsNoticeOnce          sync.Once
	eventError             error
	eventPeerCursor        int
	eventPeers             map[[32]byte]eventPeerSynced // managedEventLoop only
	standaloneMu           sync.Mutex
	standaloneConnections  map[string]int
	standaloneDisconnected map[string]int64
	userExecMu             sync.Mutex
	userExecStoreFailed    bool
	routes                 routeState // route_state.go
	isolationMu            sync.Mutex
	isolationFailed        bool
	isolationFaults        []network.IsolationFault
	isolation              isolationGate
	checkers               checkerState // checker_state.go
	reportMu               sync.Mutex
	bus                    *eventbus.Bus // report/alarm notices, see Events
	reportWake             chan struct{}
	moduleWake             chan struct{}
	moduleError            error
	missingFolders         []observability.VolumeWait // registrations whose folder this server does not have (r.mu)
	moduleErrorSince       time.Time                  // start of the current failing stretch
	appWaitMu              sync.Mutex
	appWaits               map[string]string // app step -> last logged wait reason
	renewMu                sync.Mutex
	inputPermitMu          sync.Mutex
	inputPermits           map[string]appInputPermitEntry // PrepareAppInputs gate permits by binding
	staleInputs            map[string][32]byte            // inputs step → binding already logged as stale after a secret update
	topics                 *sfcp.Topics                   // Topic channel (purpose 26), see Topics
	obsTopics              *observationTopics             // obs family on the Topic channel; nil without a mesh
	almTopics              *alarmTopics                   // alm family on the Topic channel; nil without a mesh
	engTopics              *engineTopics                  // eng family (container starts); nil without a mesh
	lgnTopics              *loginTopics                   // lgn family (login record notices); nil without a mesh
	obsPeersMu             sync.Mutex
	obsPeers               map[string][32]byte           // full members other than this server, by ID
	observationPublished   map[string]observationSentAt  // reportMu: stored report id -> last event's content digest and time
	observationStructure   map[string]observationSentAt  // reportMu: stored report id -> digest without measured numbers and time of the last structural notice
	renewSent              map[string]observationRenewal // owner: stage key -> last renewal sent
	renewSeen              map[string]observationRenewal // leader: tenant/app/stage -> last renewal admitted
	leaderSince            uint64                        // leader: when this node last became leader
	holds                  live.Table                    // every voter: the live hold table (live_holds.go)
	holdMu                 sync.Mutex
	holdInit               sync.Once
	holdInitOK             bool
	nodeShellStore         nodeShellStoreState
	holdLead               *live.Leader // leader: this term's grant state
	shellLiveMu            sync.Mutex
	shellLive              map[string]control.NodeShellLive // leader: open session -> last live report admitted
	shellLiveSent          map[string]shellLiveSent         // owner: open session -> last live report sent
	reportError            error
	deliveryErrors         map[string]string
	gitFetcher             *deployment.GitFetcher
	deliverySourceActive   atomic.Int64
	gitCredentials         map[string]config.GitCredential
	installation           *managedInstallation
	member                 memberState // member_state.go
	credentials            *credentials.Backend
	vault                  vaultState // vault_state.go
	inputLife              sync.RWMutex
	inputMu                sync.Mutex
	secretSockets          secretSockets // sfev.sock endpoints (app_secret_socket.go)
	projections            *deployment.ProjectionStore
	nativeVolumes          *volumes.NativeManager
	fixedVolumes           *volumes.FixedManager
	nodeRoots              *nodestorage.RootManager
	storageProblems        sync.Map // RootNativeKey → nodestorage.Problem, the last failed check
	activations            *volumes.Activations
	volume                 volumeState        // volume_state.go
	remoteVolumes          remoteVolumeMounts // nil until shared volumes are served on this node
	remoteMounts           *remote.Mounts     // the same, for the task start path
	sharedHome             *remote.Home
	sharedServer           *volumeshare.Server
	remoteJournal          *storage.DB
	appRefused             sync.Map // report stream -> appRefusedReport (applications.go)
	commandsAgain          sync.Map // request -> commandAgain (app_command_again.go)
	reportHold             sync.Map // report stream -> moveReportBackoff after a rejection
	// ownerWaits: collect reports held after a rejection, and managed TUN
	// sources that only wait for an unreachable peer, in the current
	// managed pass; the pass goes on to other apps and reports them last.
	ownerWaits    error
	nodeShell     *nodeShellRuntime
	softMemory    softMemoryView
	nodeKey       *nodeKeyRuntime
	nodeDisks     *nodeDiskRuntime
	nodeFirewall  *nodeFirewallRuntime
	forwardBlocks forwardBlockWatch
	clusterApps   clusterAppsState // cluster_apps_state.go
	// logs is the central container log store (engine log queue → here).
	logs *logstore.Store
	// logsPolicy is node.yaml logs (limit, keep) for the log store.
	logsPolicy config.Logs
	// defaultStorage is where this node keeps its default storage root
	// (state_dir + "-storage"), and defaultStorageNext when it may next try
	// to register it.
	defaultStorage     string
	defaultStorageNode string
	// stateDir is this node's state directory; the folder picker never lists
	// it or anything inside.
	stateDir string
	// rootPolicy is node.yaml containers (root mode, root_containers.go);
	// rootSeen is the root-grants revision the last sweep ran at.
	rootPolicy         config.NodeContainers
	rootNode           string
	roleBudget         roleBudgetState
	rootSeen           uint64
	rootSwept          bool
	defaultStorageNext time.Time
	defaultStorageDone bool
	egress             func([]network.EgressSource) error // network.SetEgress on a real server
	egressDomains      *egressDomains                     // domain cache in front of egress on a real server
	egressMu           sync.Mutex                         // one writer of the egress table at a time
	egressClusterApp   netip.Addr                         // guarded by egressMu
	networkLeaves      networkLeaveProblem                // last refused workspace network leave, logged once
	appCollects        reportOrder                        // apps whose collect failed
	appSteps           reportOrder                        // apps whose next step failed
	appWaves           reportOrder                        // apps whose wave advance failed
	ingressAutoReports reportOrder                        // refused ingress tree Auto reports
	dnsUpdateReports   reportOrder                        // refused managed DNS reports
	dnsProjectReports  reportOrder                        // refused app DNS projections
	systemNetwork      systemNetworkProblem               // why this server is not on the system network yet, for the log and host report
	lookupCaches       []*peerLookupCache
	recovery           recoveryState // `sfcd recover` result the cluster has not recorded yet
}

func Open(c config.Node) (*Runtime, error) { return OpenContext(context.Background(), c) }

// OpenContext is Open for a process that can be told to stop meanwhile: when
// stop ends, the runtime's own context ends, which ends every wait of the
// start, and the start fails. After OpenContext returns, stop has no effect.
func OpenContext(stop context.Context, c config.Node) (*Runtime, error) {
	if err := CheckClusterApps(c); err != nil {
		return nil, err
	}
	setObjectsMemoBudget()
	original := c
	var installation bootstrap.Record
	var err error
	c, installation, err = bootstrap.Effective(c)
	if err != nil {
		return nil, err
	}
	self, err := identity.Load(c.Node.IdentityDir)
	if err != nil {
		return nil, err
	}
	key := sfcp.Identity(self.Public)
	clusterID, _ := config.ClusterKey(c.Common.Cluster)
	managedCatalog := control.Policy{Cluster: clusterID, BootstrapKey: installation.Admin, TrustRoot: installation.Root.TrustRoot, Genesis: installation.Genesis}

	peers := map[sfcp.Identity]sfcp.Peer{}
	byID := map[string]sfcp.Peer{}
	servers := make([]raft.Server, 0, len(c.Common.Peers))
	for _, p := range c.Common.Peers {
		full, _ := identity.ParseKey(p.Key)
		peer := sfcp.Peer{ID: p.ID, Endpoint: p.Endpoint, Policy: sfcp.Policy{Key: sfcp.Identity(full), Member: true, Snapshot: true, Respond: true, Read: true, Report: true}}
		if installation.Join != nil {
			peer.Member, peer.Read, peer.Report, peer.Replicate = false, false, false, true
		}
		peers[peer.Key] = peer
		byID[p.ID] = peer
		suffrage := raft.Nonvoter
		if p.Voter {
			suffrage = raft.Voter
		}
		servers = append(servers, raft.Server{ID: raft.ServerID(p.ID), Address: raft.ServerAddress(p.Endpoint), Suffrage: suffrage})
	}
	if own, ok := peers[key]; !ok || own.ID != c.Node.ID {
		return nil, errors.New("local identity does not match approved node ID")
	}
	r := &Runtime{bus: eventbus.New(), waits: wait.NewHub(), Identity: self, controlIdentity: self, identityRestart: make(chan struct{}), networkEnabled: c.Modules["network"].Enabled, vps: vpsState{watcher: newVPSWatch(), tx: newVPSTXRecorder(c.Node.StateDir)}, imageTags: newImageTagCopies(c.Node.StateDir), engineImages: engine.NewImageTickets()}

	r.installation = &managedInstallation{config: original, record: installation}

	r.ctx, r.cancel = context.WithCancel(context.Background())
	unwatch := context.AfterFunc(stop, r.cancel)
	defer unwatch()
	ok := false
	defer func() {
		if !ok {
			_ = r.Close()
		}
	}()
	var peerCache, controlPeerCache peerLookupCache
	r.lookupCaches = []*peerLookupCache{&peerCache, &controlPeerCache}
	lookupPurpose := func(key sfcp.Identity, purpose sfcp.Purpose) (sfcp.Peer, bool) {
		packetPolicy := purpose == 0 || purpose == sfcp.Packet || purpose == sfcp.PathControl
		cache := &controlPeerCache
		if packetPolicy {
			cache = &peerCache
		}
		r.mu.RLock()
		engine := r.engine
		r.mu.RUnlock()
		var view cluster.View
		var readErr error
		if engine != nil {
			view, readErr = engine.Read(context.Background(), false)
		}
		peer, ok := cache.resolve(engine, view, readErr, key, func() (sfcp.Peer, bool) {
			err := readErr
			peer, known := peers[key]
			member := known && peer.Member
			if !known {
				peer = sfcp.Peer{ID: hex.EncodeToString(key[:]), Policy: sfcp.Policy{Key: key}}
			}
			actor := hex.EncodeToString(key[:])
			allowed := actor == c.Common.Admin && engine == nil
			if engine != nil {

				peer, member = sfcp.Peer{ID: actor, Policy: sfcp.Policy{Key: key}}, false
				if err == nil {
					if directory, e := managedCatalog.Members(view.State); e == nil {
						if directory.HistoricalMemberKey([32]byte(key)) && !directory.ReplicationKey([32]byte(key)) {
							return sfcp.Peer{}, false
						}
						for _, entry := range directory.Entries {
							if entry.CurrentPeer().Key == actor {
								member = directory.MemberKey([32]byte(key))
								replicate := directory.ReplicationKey([32]byte(key))
								// Retained historic proof keys never fall through into
								// the generic ephemeral User TLS admission below.
								if membership.FullMember(entry) && !replicate {
									return sfcp.Peer{}, false
								}
								peer = sfcp.Peer{ID: entry.Peer.ID, Endpoint: entry.Peer.Endpoint, Policy: sfcp.Policy{Key: key, Replicate: replicate, Member: member, Snapshot: replicate, Respond: true, Read: member, Report: member}}
								break
							}
						}
					}
				}
				if installation.Join != nil && installation.Root.Installed.Index == 0 && (err != nil || view.RaftIndex < installation.Join.MinimumIndex) && !member {
					if seed, ok := peers[key]; ok {
						peer = seed
					} else if seed, ok := r.joinSeed(key, ""); ok {
						peer = seed
					}
				}

				if err == nil {
					rights, _, _, known := view.State.Principal(actor)
					allowed = known && rights != 0
					if packetPolicy && member && r.networkEnabled {

						directory, memberErr := managedCatalog.Members(view.State)
						peer.Tunnel = memberErr == nil && directory.WorkKey(r.Identity.Public) && directory.WorkKey([32]byte(key)) && (managedTunnelGrant(view.State, r.Identity.Public, [32]byte(key), managedCatalog) || managedCatalog.RouteTransportAllowed(view.State, r.Identity.Public, [32]byte(key)))

					}
				}
			}
			if allowed {
				peer.Manage = true
				peer.Read = true
			}

			peer.Manage = false
			peer.Read = member

			// Public user-auth admission proves only the ephemeral TLS key. The
			// User-purpose adapter verifies registered credentials/session grants.
			peer.UserAuth = true
			if engine := r.Engine(); engine != nil {
				peer.UserAuth = engine.ModuleEnabled()
			}
			return peer, member || peer.Replicate || allowed || peer.UserAuth
		})
		// A voter `sfcd recover` dropped stays refused until the cluster
		// records it as retired: it must not rejoin with its old configuration.
		if ok && r.recovery.denied(peer.ID) {
			return sfcp.Peer{}, false
		}
		return peer, ok
	}
	policy := desired.Policy{Cluster: clusterID, Owners: map[string][32]byte{}}
	for _, p := range peers {
		pub := [32]byte(p.Key)
		policy.Owners[desired.Owner(clusterID, pub)] = pub
	}
	r.policy, r.owner = policy, desired.Owner(clusterID, self.Public)
	r.Mesh, err = sfcp.NewTransportWithPurposeLookup(self, clusterID, lookupPurpose)
	if err != nil {
		return nil, err
	}
	// Until the installation is proven, peers' requests can arrive before
	// membership is loaded; their refusals are summarized, not logged each.
	if err = r.startTopics(); err != nil {
		return nil, err
	}
	if err = r.startObservationTopics(c.Node.ID); err != nil {
		return nil, err
	}
	if err = r.startAlarmTopics(c.Node.ID); err != nil {
		return nil, err
	}
	if err = r.startEngineTopics(c.Node.ID); err != nil {
		return nil, err
	}
	if err = r.startLoginTopics(c.Node.ID); err != nil {
		return nil, err
	}
	if h, ok := hostMemory(); ok {
		if high, _, err := c.Memory.DaemonsBytes(h.RAM); err == nil {
			r.Mesh.SetMemoryBound(high)
		}
	}
	r.Mesh.SetStarting(true)
	r.Mesh.SetInboundOnly(c.Node.InboundOnly)
	if err = r.Mesh.EnableDiscovery(c.Node.ID); err != nil {
		return nil, err
	}
	if err = listenNodeAddress(r.ctx, c.BindAddress(), c.Node.Bind != "", r.Mesh.Listen); err != nil {
		return nil, err
	}
	var raftPeers raftMembers
	resolve := func(id raft.ServerID, address raft.ServerAddress) (sfcp.Peer, bool) {

		if engine := r.Engine(); engine != nil {
			if view, err := engine.Read(context.Background(), false); err == nil {
				if directory, err := raftPeers.directory(view.State, managedCatalog.Members); err == nil {
					if entry, found := directory.Entry(string(id)); found && entry.EndpointMatches(string(address)) {
						full, _ := identity.ParseKey(entry.CurrentPeer().Key)
						return lookupPurpose(sfcp.Identity(full), sfcp.Raft)
					}
				}
			}
		}
		if installation.Join != nil && installation.Root.Installed.Index == 0 {
			seed, found := byID[string(id)]
			if !found {
				seed, found = r.joinSeed(sfcp.Identity{}, string(id))
			}
			if found && seed.Endpoint == string(address) {
				peer, ok := lookupPurpose(seed.Key, sfcp.Raft)
				return peer, ok && peer.ID == string(id) && (peer.Member || peer.Replicate)
			}
		}
		return sfcp.Peer{}, false
	}
	// unjoined: a server whose join never confirmed its install (a learner
	// with no ack). It has no vote and no work, so it does not hold a
	// feature back; an old build there halts on an entry it cannot apply
	// (upgrades.md 3-4). A learner whose server is gone (vps1 2026-12-10)
	// must not keep its join from being given up.
	unjoined := func(id raft.ServerID) bool {
		engine := r.Engine()
		if engine == nil {
			return false
		}
		view, err := engine.Read(context.Background(), false)
		if err != nil {
			return false
		}
		directory, err := raftPeers.directory(view.State, managedCatalog.Members)
		if err != nil {
			return false
		}
		entry, found := directory.Entry(string(id))
		return found && entry.Phase == membership.Learner && entry.Ack == nil
	}
	manifestID := control.ManagedManifest(installation.Root.Cluster, installation.Admin, installation.Genesis)
	options := cluster.Options{ID: c.Node.ID, Root: c.Node.StateDir, Admin: c.Common.Admin, Cluster: clusterID, Mesh: r.Mesh, Resolve: resolve, Unjoined: unjoined, Servers: servers, Manifest: manifestID, Validate: policy.Validate, ReadModule: r.readModule}
	options.Prepared = func(engine *cluster.Engine) {
		// A recovery plan ran inside cluster.Open just before this.
		if err := r.recovery.load(c.Node.StateDir); err != nil {
			logsub.Warnf(logsub.Diag, "quorum recovery result unreadable: %v", err)
		}
		// Publish the verified durable directory before the SDK starts peer
		// traffic; old static seeds must not revive a removed managed member.
		r.mu.Lock()
		r.engine = engine
		r.mu.Unlock()
		engine.OnLeaderChange(func() { r.waits.Notify(wait.Leader) })
		// A leadership won before the hook was set is not observed again.
		r.waits.Notify(wait.Leader)
	}

	options.Bootstrap = installation.Root.Intent == "init" && installation.Root.Installed.Index == 0
	options.TrackConfiguration = true
	options.IdentityTransitions = lifecycle.OwnIdentityTransitions(installation.Root.Keys)

	if err = r.openGit(c); err != nil {
		return nil, err
	}
	if err = r.openVaults(c); err != nil {
		return nil, err
	}

	if err = r.openVaultApprovals(c.Node.StateDir); err != nil {
		return nil, err
	}
	if r.logs, err = logstore.Open(filepath.Join(c.Node.StateDir, "logs")); err != nil {
		return nil, err
	}
	r.logsPolicy = c.Logs

	catalog := managedCatalog
	for key, peer := range peers {
		if peer.Member {
			catalog.Issuers = append(catalog.Issuers, [32]byte(key))
		}
	}
	controlHooks(&options, catalog)
	options.CommandModule = r.appCommand
	r.controlPolicy = catalog

	options.EventProjection = catalog.ProjectEvents

	options.NodeCLIAllowed = catalog.NodeCLIAllowed
	engine, err := cluster.Open(options)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.engine = engine
	r.mu.Unlock()
	engine.OnLeaderChange(func() { r.waits.Notify(wait.Leader) })
	// A leadership won before the hook was set is not observed again.
	r.waits.Notify(wait.Leader)
	r.Mesh.OnPeerConnected(func(p sfcp.Peer) { r.waits.Notify(wait.Contact, p.ID) })
	r.Mesh.OnPeerLost(func(p sfcp.Peer) { r.waits.Notify(wait.Contact, p.ID) })
	// A node that says it shuts down is back within seconds: the ingress holds
	// new requests to its backends for a while instead of answering 503.
	r.Mesh.OnPeerShutdown(func(p sfcp.Peer) {
		if r.ingress != nil {
			r.ingress.NodeShutdown(p.ID)
		}
	})

	if err = r.serveAppInputFetch(); err != nil {
		return nil, err
	}

	nativeConfig := c

	nativeConfig.Node.StateDir = bootstrap.NativeOwnerPath(original, installation, self.Public)
	for _, transition := range installation.Root.Keys {
		for _, old := range [][32]byte{transition.Proof.Old, transition.Proof.New} {
			r.policy.Owners[desired.Owner(clusterID, old)] = old
		}
	}

	r.nativeRoot = nativeConfig.Node.StateDir
	r.engineStopListDir = original.Node.StateDir
	r.stateDir = original.Node.StateDir
	r.defaultStorage, r.defaultStorageNode = defaultStoragePath(original.Node.StateDir), c.Node.ID
	r.clusterApps.stateDir = original.Node.StateDir
	r.rootPolicy, r.rootNode = c.Containers, c.Node.ID
	// Before openModules: its loops read r.nodeDisks without a lock.
	if err = r.openNodeDisks(original.Node.StateDir); err != nil {
		return nil, err
	}
	r.installDiskNames()
	// Before the modules: the saved rules are back before anything listens.
	if err = r.openNodeFirewall(r.ctx, original.Node.StateDir, c.Node.ID, c.BindAddress(), c.Firewall); err != nil {
		return nil, err
	}
	if err = r.openModules(nativeConfig, peers); err != nil {
		return nil, err
	}
	r.Mesh.OnMemberSession(func(p sfcp.Peer) { r.peerReturned(p.ID) })

	if err = r.openHistoricalOwners(c, original, installation, peers); err != nil {
		return nil, err
	}
	r.warnForeignBridges()
	if err = r.openNodeShell(c.Node.ID, original.Node.StateDir, c.NodeShell); err != nil {
		return nil, err
	}
	r.startNodeKey(c.Node.ID)
	if err = r.openServiceCalls(c); err != nil {
		return nil, err
	}
	if err = r.serveCheckerArtifacts(); err != nil {
		return nil, err
	}
	if err = r.serveCheckerProbes(); err != nil {
		return nil, err
	}
	if err = r.serveVolumeTransfers(); err != nil {
		return nil, err
	}

	if err = engine.ServeManagement(); err != nil {
		return nil, err
	}
	{
		var external *credentials.Backend
		if p := c.Credentials; p != nil {
			external, err = credentials.OpenLocal(p.Profile, p.Address, p.Mount, p.Namespace, p.CAFile, p.TokenFile)
			if err != nil {
				return nil, err
			}
		}
		// Every node has the builtin store; an installed Vault is added next to it.
		if r.credentials, err = credentials.NewBackends(builtinLedger{r}, external); err != nil {
			external.Close()
			return nil, err
		}
		service := userauth.Service{Engine: engine, Mesh: r.Mesh, Self: self, Policy: catalog, Credentials: r.credentials, Enabled: engine.ModuleEnabledAt, RecoveryReporter: r.recoveryReport, ImageSeen: &userauth.ImageSeen{}}

		changes := &userauth.ChangeFeed{Engine: engine, Policy: catalog}
		go changes.Run(r.ctx)
		service.Changes = changes
		service.Events = r.bus
		service.NodeShellLifetime = r.ctx
		service.NodeShellOpen = func(ctx context.Context, id string) (userauth.NodeShellStream, error) {
			return r.OpenNodeShell(ctx, id)
		}
		service.NodeDrainPlanner = r.nodeDrainPlan
		service.NodeForceProbe = r.nodeForceProbe
		service.NodeDiagnostics = r.nodeDiagnostics
		service.NodeLogs = r.nodeLogs
		service.ClusterImages = r.clusterImagesQuery
		service.NodeSfcdLogs = r.nodeSfcdLogs
		service.NodeInspect = r.nodeInspect
		service.NodeKeyStatus = r.nodeKeyStatus
		service.NodeDirs = r.nodeDirs
		service.NodeEngine = r.nodeEngine
		service.NodeEngineChange = r.changeNodeEngine
		service.NodeEngineChangeReady = func() bool { return r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeEngineChangeV1) }
		service.NodeDiskChanger = r.nodeDiskChange
		service.LogsClearer = r.clearLogs
		service.StoredLogsReader = r.storedLogs
		service.NodeFirewall = r.nodeFirewallRequest
		service.IngressSlotHold = r.ingressSlotHold
		service.IngressSlotHoldPeer = r.ingressSlotHoldPeer
		service.WebHandoverTaken = r.takeStartHandover
		service.WebWriter = r.webWriterStatus
		service.IngressHealth = r.ingressHealth
		service.IngressHealthLister = r.readIngressHealthList
		service.VaultWriter = r.writeVault
		service.VaultApprover = r.approveVault
		service.CertificateWriter = r.writeCertificate
		service.ProviderCredentialSealer = r.sealProviderCredential
		service.ProviderKeyLender = r.lendProviderKey
		service.VPSOfferReader = r.readVPSOffer
		service.VPSStatusReader = r.readVPSStatus
		service.NodeShellLiveReader = r.readNodeShellLive
		service.VPSLogsReader = r.readVPSLogs
		service.VPSLoginReader = r.readVPSLogin
		service.VPSJoinRetrier = r.retryVPSJoin
		service.OwnedVPSStatusReader = r.readOwnedVPSStatus
		service.OwnedVPSInstancesReader = r.readOwnedVPSInstances
		service.ClusterBackupMaster = r.certificateMaster
		service.SealSource = r.sealSource
		service.IngressObserver = r.readIngresses
		service.IngressLister = r.readIngressList
		service.ServiceCaller = r.callService
		service.LifecycleTrial = r.trialLifecycle
		service.ServiceCallLimiter = &r.serviceCallLimit
		service.CDProber = r.probeCD
		service.ContainerObserver = r.containerObservation
		service.ExternalRegistryProber = r.externalRegistryProbe
		service.ImageResolver = r.resolveImage
		service.RegistryCatalog = r.registryCatalogue
		service.RegistryPrune = r.registryPrune
		service.ImageBuildDraft = r.imageBuildDraft
		service.ImageBuildGit = r.saveImageBuildGit
		service.ImageBuildTransfer = r.imageBuildTransfer
		service.FolderBuilds = r.folderTarget
		service.ImageBuildSource = r.checkImageBuildSource
		service.ImageBuildContent = r.imageBuildContent
		service.ImageBuildCaches = r.imageBuildCacheInventory
		service.ImageBuildCache = r.imageBuildCache
		service.ImageBuildLogs = r.imageBuildLogs
		service.ImageContent = r.openImageContent
		service.RegistryPush = r.openRegistryPush
		service.ImageBuildBaseContent = r.openImageBuildBaseContent
		service.EventReader = r.readEvents
		service.LoginRecorder = r.recordLogin
		service.LoginRecords = r.loginRecords
		service.DNSUpstreamStatus = r.dnsUpstreamStatus
		service.DNSUpstreamFailures = r.dnsUpstreamFailures
		service.ImageCachePlanner = r.imageCachePlan
		service.ContainerPlanner = r.containerSessionPlan
		service.ContainerLifetime = r.ctx
		service.ContainerRunner = r.runContainerSession
		service.ContainerExecObserver = r.containerExecStatus
		service.VolumeFiles = r.runVolumeFile
		service.VolumeObserver = r.volumeUsage
		service.VolumeMountObserver = r.volumeMounts
		service.VolumeSourceObserver = r.volumeBackupSource
		service.VolumeMoveObserver = r.volumeMoveRecipe
		service.NodeStorageObserver = r.nodeStorageSpace
		service.NodeObservations = r.nodeObservations
		service.StoredObservations = r.storedObservationsNow
		service.ListenerWaits = r.listenerWaits
		service.NodePauseStatus = r.readPauseStatus
		if r.obsTopics != nil {
			service.WantObservations = func() func() { return r.obsTopics.want(true) }
		}
		service.WantLogins = r.wantLogins
		service.NetworkObserver = r.networkClosureRead
		service.DNSObserver = r.networkDNSRead
		service.LifecycleSourceReader = r.readLifecycleSource
		service.CheckerSources = checkerSourceBackend{r}

		if err = service.Serve(); err != nil {
			return nil, err
		}
	}

	if err = r.serveCertificateMaterial(); err != nil {
		return nil, err
	}
	if err = r.serveNodeKey(); err != nil {
		return nil, err
	}
	if err = r.serveBackendSync(); err != nil {
		return nil, err
	}
	if err = r.serveNodeEngine(); err != nil {
		return nil, err
	}
	if err = r.serveNodeDirs(); err != nil {
		return nil, err
	}
	if err = r.serveIngressConnect(); err != nil {
		return nil, err
	}
	if err = r.serveVaultValue(); err != nil {
		return nil, err
	}
	if err = r.serveMembership(); err != nil {
		return nil, err
	}
	r.wg.Add(1)
	go r.bookWakeLoop()
	r.wg.Add(1)
	go r.memberLoop()
	r.meshLinkLoop()
	r.wg.Add(1)
	go r.deliverySourceLoop()
	r.vpsLoop()
	r.vpsTrafficLoop()
	r.logPruneLoop()
	r.appFactsLoop()
	r.tombstonePurgeLoop()
	r.liveHoldsLoop()
	r.profileDir = filepath.Join(c.Node.StateDir, "profiles")
	r.memoryProfileLoop(r.profileDir)
	r.nodeMemoryLoop()

	if !unwatch() {
		return nil, stop.Err()
	}
	ok = true
	return r, nil
}
func (r *Runtime) Engine() *cluster.Engine { r.mu.RLock(); defer r.mu.RUnlock(); return r.engine }
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		started := time.Now()
		phase := func(name string) {
			logsub.Infof(logsub.Diag, "runtime shutdown: stage=%s elapsed=%s", name, time.Since(started))
		}
		if r.ingress != nil {
			// Requests in flight finish while their context is live; new
			// connections queue in the fd store for the next sfcd.
			phase("ingress-drain")
			r.ingress.DrainGateways()
		}
		// Requests forwarded for other servers' gateways that are in progress
		// finish while the sessions that carry them are up.
		if waited, cut := r.forwards.drain(forwardDrainLimit); waited != 0 {
			logsub.Infof(logsub.Diag, "runtime shutdown: stage=forwards waited=%d cut=%d elapsed=%s", waited, cut, time.Since(started))
		}
		phase("cancel")
		if r.cancel != nil {
			r.cancel()
		}
		if r.Mesh != nil && !r.historicalOwner {
			phase("unix-admission")
			// Stop local producers before waiting for modules/consensus. Keep
			// SFCP peer paths alive for their existing retirement/closure.
			r.closeErr = errors.Join(r.closeErr, r.Mesh.CloseUnix())
		}
		for _, owner := range r.nativeOwners {
			if owner.cancel != nil {
				owner.cancel()
			}
		}
		phase("node-shells")
		r.closeNodeShells()
		r.closeErr = errors.Join(r.closeErr, r.closeNodeShellStore())
		phase("workers")
		r.wg.Wait()
		for _, owner := range r.nativeOwners {
			r.closeErr = errors.Join(r.closeErr, owner.Close())
		}
		r.closeErr = errors.Join(r.closeErr, r.imageBuild.shutdownError)
		phase("registry-owners")
		r.closeErr = errors.Join(r.closeErr, r.closeRegistryOwners(context.Background()))
		r.closeErr = errors.Join(r.closeErr, r.closeClusterImages())
		phase("input-lock")
		r.inputLife.Lock()
		defer r.inputLife.Unlock()
		phase("vault-approval-lock")
		r.vault.approvalLife.Lock()
		defer r.vault.approvalLife.Unlock()
		phase("module-lock")
		r.life.Lock()
		r.closed = true
		r.closeErr = errors.Join(r.closeErr, r.closeImageBuildContent())
		r.logPages.Clear()
		phase("cluster-apps")
		r.closeErr = errors.Join(r.closeErr, r.shutdownClusterApps())
		if r.ingress != nil {
			phase("ingress")
			r.closeErr = errors.Join(r.closeErr, r.ingress.Close())
		}
		if r.dns != nil {
			phase("dns")
			r.closeErr = errors.Join(r.closeErr, r.dns.Close())
		}
		if r.tunnel != nil {
			phase("tunnel")
			r.closeErr = errors.Join(r.closeErr, r.tunnel.Close())
		}
		phase("routes")
		r.routes.mu.Lock()
		if r.routes.driver != nil {
			r.closeErr = errors.Join(r.closeErr, r.routes.driver.Close())
		}
		r.routes.mu.Unlock()
		if r.workload != nil {
			phase("workload")
			r.closeErr = errors.Join(r.closeErr, r.workload.Close())
		}
		if r.volume.backups != nil {
			phase("backup-artifacts")
			r.closeErr = errors.Join(r.closeErr, r.closeVolumeBackups())
		}
		if r.sharedHome != nil {
			phase("shared-volumes")
			r.closeErr = errors.Join(r.closeErr, r.sharedHome.Close())
		}
		if r.remoteMounts != nil {
			phase("remote-volumes")
			r.remoteMounts.Close()
		}
		if r.remoteJournal != nil {
			r.closeErr = errors.Join(r.closeErr, r.remoteJournal.Close())
		}
		if r.activations != nil {
			phase("activations")
			r.closeErr = errors.Join(r.closeErr, r.activations.Close())
		}
		if r.nativeVolumes != nil {
			phase("native-volumes")
			r.closeErr = errors.Join(r.closeErr, r.nativeVolumes.Close())
		}
		if r.fixedVolumes != nil {
			phase("fixed-volumes")
			r.closeErr = errors.Join(r.closeErr, r.fixedVolumes.Close())
		}
		if r.nodeDisks != nil {
			phase("node-disks")
			r.closeErr = errors.Join(r.closeErr, r.nodeDisks.Close())
		}
		if r.nodeFirewall != nil {
			phase("node-firewall")
			r.closeErr = errors.Join(r.closeErr, r.nodeFirewall.Close())
		}
		if r.nodeRoots != nil {
			phase("node-roots")
			r.closeErr = errors.Join(r.closeErr, r.nodeRoots.Close())
		}
		if r.projections != nil {
			phase("projections")
			r.closeErr = errors.Join(r.closeErr, r.projections.Close())
		}
		if r.network != nil {
			phase("network")
			r.closeErr = errors.Join(r.closeErr, r.network.Close())
		}
		if r.docker != nil {
			phase("docker")
			r.closeErr = errors.Join(r.closeErr, r.docker.Close())
		}
		if r.reports != nil {
			phase("checker-reports")
			r.closeErr = errors.Join(r.closeErr, r.closeCheckerSources())
			r.closeErr = errors.Join(r.closeErr, r.reports.Close())
		}
		phase("vault-backends")
		if !r.historicalOwner {
			for _, backend := range r.vault.backends {
				if backend.writer != nil {
					r.closeErr = errors.Join(r.closeErr, backend.writer.Close())
				}
				backend.provider.Close()
			}
			if r.vault.builtin != nil {
				r.closeErr = errors.Join(r.closeErr, r.vault.builtin.Close())
			}
		}
		if r.vault.approvals != nil {
			r.closeErr = errors.Join(r.closeErr, r.vault.approvals.Close())
		}
		r.life.Unlock()
		if e := r.Engine(); e != nil && !r.historicalOwner {
			phase("consensus")
			r.closeErr = errors.Join(r.closeErr, e.Close())
		}
		if r.Mesh != nil && !r.historicalOwner {
			phase("peer-transport")
			if err := r.Mesh.Close(); r.closeErr == nil {
				r.closeErr = err
			}
		}
		if r.credentials != nil && !r.historicalOwner {
			phase("credentials")
			r.credentials.Close()
		}
		phase("complete")
	})
	return r.closeErr
}

// Events is the bus of accepted-report notices (eventbus.TopicReport) the
// Event purpose and the web daemon's live updates subscribe to.
func (r *Runtime) Events() *eventbus.Bus { return r.bus }
