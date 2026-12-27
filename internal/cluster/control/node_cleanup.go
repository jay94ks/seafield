// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// NodeCleanupsKey is the book of node cleanups: what the cluster gave up
// (abandoned) of a server that left it for good (node remove --force).
//
// Abandoned is not closed. A closure is the owner's own signed proof that its
// native resources are gone; a removed server can no longer sign, and
// node_force.go never pretends one was observed. A cleanup only says: the
// cluster stops waiting for these records and lets them go; what is left on
// that host belongs to a key no server works with any more. The book is
// append-only; cleaning the same server again adds only what is new.
const NodeCleanupsKey = "control/node-cleanups"

// NodeCleanupAction is the user action of `sfcli node cleanup`.
const NodeCleanupAction = "cleanup-node"

// Item states in a cleanup plan.
const (
	// CleanupAbandon: this cleanup lets the record go.
	CleanupAbandon = "abandon"
	// CleanupBlocked: it can go only after another step (Reason).
	CleanupBlocked = "blocked"
	// CleanupKept: it stays (Reason): it follows the node name, or it holds
	// data that is taken over only by an explicit adopt.
	CleanupKept = "kept"
)

type NodeCleanupQuery struct{ Node string }

// NodeCleanupItem is one record a removed server left behind.
type NodeCleanupItem struct {
	Kind, Target string
	State        string
	Reason       string `json:",omitempty"`
}

// NodeCleanupPlan is what a cleanup of Node would do now. Expected is the
// cleanup book revision the change signs. Done: nothing is left to let go
// or blocked (only kept records remain).
type NodeCleanupPlan struct {
	Schema   uint8
	Cluster  [32]byte
	Node     string
	Key      [32]byte
	Phase    lifecycle.Phase
	Expected uint64
	Items    []NodeCleanupItem
	Done     bool
}

func (p NodeCleanupPlan) Valid() bool {
	if p.Schema != 1 || p.Cluster == ([32]byte{}) || !lifecycle.ValidID(p.Node) || p.Key == ([32]byte{}) || p.Phase != lifecycle.Removed && p.Phase != lifecycle.Retired || len(p.Items) > 4096 {
		return false
	}
	open := false
	for _, it := range p.Items {
		switch it.State {
		case CleanupAbandon, CleanupBlocked:
			open = true
		case CleanupKept:
		default:
			return false
		}
		if it.Kind == "" || it.Target == "" || len(it.Kind)+len(it.Target)+len(it.Reason) > 1024 {
			return false
		}
	}
	return p.Done == !open
}

// NodeCleanupChange is the cleanup-node payload: the removed server and the
// key of the incarnation being cleaned up.
type NodeCleanupChange struct {
	Node string
	Key  [32]byte
}

// AbandonedSource is one record a cleanup let go. Key is the record's state
// key (a network source) or "network/<scope>/<id>" for a network member;
// Generation is the record's generation.
type AbandonedSource struct {
	Kind, Key            string
	Generation, Revision uint64
}

// NodeCleanup is one committed cleanup.
type NodeCleanup struct {
	Origin    UserOperation
	Node      string
	Key       [32]byte
	At        uint64
	Abandoned []AbandonedSource
}

type NodeCleanupBook struct {
	Revision uint64
	Records  []NodeCleanup
	// Dropped counts the oldest records let go once nothing could ask
	// about them any more (근본 수정 6): record i was appended at revision
	// Dropped+i+1.
	Dropped uint64 `json:",omitempty"`
}

type nodeCleanupCheckpoint struct {
	Schema  uint8
	Cluster [32]byte
	Book    NodeCleanupBook
}

const maxNodeCleanups = 1024

func (p Policy) NodeCleanups(s state.State) (NodeCleanupBook, error) {
	raw, revision, err := readCheckpoint(s, NodeCleanupsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return NodeCleanupBook{}, err
	}
	if raw == nil {
		return NodeCleanupBook{Records: []NodeCleanup{}}, nil
	}
	var disk nodeCleanupCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Book.Revision != revision || disk.Book.Revision != disk.Book.Dropped+uint64(len(disk.Book.Records)) || len(disk.Book.Records) == 0 || len(disk.Book.Records) > maxNodeCleanups {
		return NodeCleanupBook{}, ErrCatalog
	}
	for _, r := range disk.Book.Records {
		var change NodeCleanupChange
		if r.Origin.VerifyOriginal(p.Cluster) != nil || r.Origin.Change.Action != NodeCleanupAction || canonical(r.Origin.Change.Payload, &change) != nil || change.Node != r.Node || change.Key != r.Key || len(r.Abandoned) == 0 || r.At < uint64(max(r.Origin.At, 0)) {
			return NodeCleanupBook{}, ErrCatalog
		}
		for _, a := range r.Abandoned {
			if a.Kind == "" || a.Key == "" || a.Generation == 0 || a.Revision < a.Generation {
				return NodeCleanupBook{}, ErrCatalog
			}
		}
	}
	return disk.Book, nil
}

// abandonedBy reports the cleanup that let record key at generation go, and
// the cleanup book revision that appended it, if any. Every book that would
// otherwise wait for the owner's own closure of a record asks this one
// function. Record i was appended at revision Dropped+i+1 and only records
// nothing can ask about leave, so the answer for a key never changes once
// given (replay-stable).
func (p Policy) abandonedBy(s state.State, key string, generation uint64) (NodeCleanup, uint64, bool) {
	book, err := p.NodeCleanups(s)
	if err != nil || generation == 0 {
		return NodeCleanup{}, 0, false
	}
	for i, r := range book.Records {
		for _, a := range r.Abandoned {
			if a.Key == key && a.Generation == generation {
				return r, book.Dropped + uint64(i) + 1, true
			}
		}
	}
	return NodeCleanup{}, 0, false
}

// goneServer is the removed server node and every key it held (its
// current key and the ones it rotated through). No server works with any
// of them any more.
func (p Policy) goneServer(s state.State, node string) (lifecycle.Phase, [32]byte, map[[32]byte]bool, error) {
	d, err := p.Members(s)
	if err != nil {
		return "", [32]byte{}, nil, err
	}
	phase, gone := d.GonePhase(node)
	entry, ok := d.Entry(node)
	if !gone || !ok || !membership.FullMember(entry) {
		return "", [32]byte{}, nil, access.ErrConflict
	}
	current, keys, err := entryKeys(entry)
	if err != nil {
		return "", [32]byte{}, nil, err
	}
	for k := range keys {
		if d.WorkKey(k) || d.MemberKey(k) {
			return "", [32]byte{}, nil, access.ErrConflict
		}
	}
	return phase, current, keys, nil
}

// entryKeys is a server entry's current key and every key it held.
func entryKeys(entry membership.Entry) ([32]byte, map[[32]byte]bool, error) {
	current, err := identity.ParseKey(entry.CurrentPeer().Key)
	if err != nil {
		return [32]byte{}, nil, ErrCatalog
	}
	keys := map[[32]byte]bool{current: true}
	if k, err := identity.ParseKey(entry.Peer.Key); err == nil {
		keys[k] = true
	}
	for _, row := range entry.Keys {
		keys[row.Proof.Old], keys[row.Proof.New] = true, true
	}
	delete(keys, [32]byte{})
	return current, keys, nil
}

// nodeCleanupRun is one pass over what node left: the plan items and, for
// a change, the writes that let the abandonable records go.
type nodeCleanupRun struct {
	items     []NodeCleanupItem
	abandoned []AbandonedSource
	writes    map[string][]byte
	// res is the resources record as this cleanup changed it so far (the
	// network members and registry reservations share one checkpoint).
	res *Resources
	// at is the cleanup book revision a record appended now gets.
	at uint64
}

// nodeCleanupSection is one book's part of a node cleanup: it lists the
// records of the removed server node (its keys) in run.items, and for the
// abandonable ones adds the writes that let them go. Every book or module
// that keeps a record naming a server, its id or one of its keys, either
// registers a section here or is listed as keeping it on purpose in
// node_cleanup_refs_test.go (nodeRefsKept). That test removes a server and
// fails on any other record that still names it, so a new book cannot
// leave a removed server's records behind unnoticed (근본 수정 1(b)).
type nodeCleanupSection struct {
	name string
	run  func(p Policy, s state.State, node string, keys map[[32]byte]bool, run *nodeCleanupRun) error
}

// nodeCleanupSections, in order: network members first (their sources),
// then registry runs, app claims, and last what the cleanup keeps.
var nodeCleanupSections = []nodeCleanupSection{
	{"networks", func(p Policy, s state.State, node string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
		return p.cleanupNetworks(s, node, keys, run)
	}},
	{"registries", func(p Policy, s state.State, _ string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
		return p.cleanupRegistries(s, keys, run)
	}},
	{"claims", func(p Policy, s state.State, _ string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
		return p.cleanupClaims(s, keys, run)
	}},
	{"kept", func(p Policy, s state.State, node string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
		return p.cleanupKept(s, node, keys, run)
	}},
}

func cleanupNetworkTarget(v tenancy.Network) string {
	if v.System {
		return tenancy.SystemNetwork
	}
	name := v.Logical
	if name == "" {
		name = v.ID
	}
	return v.Tenant + "/" + name
}

func networkMemberCleanupKey(v tenancy.Network) string {
	return "network/" + v.Scope() + "/" + v.ID
}

// cleanupNetworks lets go of the removed server's network members (system
// and workspace TUN members) and their Bridge and TUN sources. A member
// still holding addresses, a route, a bridge or a change in progress is
// blocked and stays.
func (p Policy) cleanupNetworks(s state.State, node string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
	r, err := p.Resources(s)
	if err != nil {
		return err
	}
	projection, err := p.ProjectResources(s)
	if err != nil {
		return err
	}
	authority, err := projection.addressAuthority(p.Cluster)
	if err != nil {
		return err
	}
	dns, err := p.ManagedDNS(s)
	if err != nil {
		return err
	}
	members := r.Networks.AllNetworks()
	slices.SortFunc(members, func(a, b tenancy.Network) int { return strings.Compare(a.Scope()+"/"+a.ID, b.Scope()+"/"+b.ID) })
	touched := map[[2]string]bool{}
	changed := false
	for _, v := range members {
		if v.Node != node || !keys[v.Owner] {
			continue
		}
		item := NodeCleanupItem{Kind: "network-member", Target: cleanupNetworkTarget(v), State: CleanupAbandon}
		remaining := 0
		for _, m := range r.Networks.AllNetworks() {
			if m.Tenant == v.Tenant && m.Logical == v.Logical && v.Logical != "" {
				remaining++
			}
		}
		if remaining <= 1 && !v.System && v.Logical != "" && dns[services.ManagedDNSKey(v.Tenant, v.Logical)].Definition.Policy.Enabled {
			item.State, item.Reason = CleanupBlocked, "NETWORK_DNS_ON: turn the network's DNS off first; it is the last member"
			run.items = append(run.items, item)
			continue
		}
		nextAuthority, nextNetworks, e := authority.AbandonMember(r.Networks, v, func() (tenancy.Networks, error) {
			return r.Networks.Abandon(v.Tenant, v.ID, v.Owner)
		})
		if e != nil {
			item.State = CleanupBlocked
			switch {
			case errors.Is(e, tenancy.ErrBridgeAttached):
				item.Reason = "BRIDGE_ATTACHED: close the virtual bridge on this network first"
			case !authority.NetworkReferencesSettled(v):
				item.Reason = "ADDRESSES_IN_USE: containers or services of this server still hold addresses here"
			default:
				item.Reason = "NETWORK_BUSY: a route or a network change still names this member"
			}
			run.items = append(run.items, item)
			continue
		}
		authority, r.Networks, changed = nextAuthority, nextNetworks, true
		run.items = append(run.items, item)
		run.abandoned = append(run.abandoned, AbandonedSource{Kind: "network-member", Key: networkMemberCleanupKey(v), Generation: v.Generation, Revision: v.Revision})
		if v.Logical == "" {
			continue
		}
		touched[[2]string{v.Tenant, v.Logical}] = true
		for _, kind := range []string{"bridge", "tun"} {
			key := (tenancy.SourceIdentity{Kind: kind, Tenant: v.Tenant, Network: v.Logical, Node: v.Node}).Key()
			if o := s.Object(key); o.Present {
				run.writes[key] = nil
				run.abandoned = append(run.abandoned, AbandonedSource{Kind: kind, Key: key, Generation: o.Generation, Revision: o.Revision})
			}
		}
	}
	if !changed {
		return nil
	}
	writes, err := p.networkTransitionWrites(s, authority, r.Networks, "", "", false)
	if err != nil {
		return err
	}
	resources, code := p.resourceCheckpoint(s, r)
	if code != state.Applied {
		return ErrCatalog
	}
	for k, v := range resources {
		writes[k] = v
	}
	run.res = &r
	// The members that stay keep their device; only their TUN route set
	// loses the abandoned peer, as for a member that left on its own.
	for scope := range touched {
		if !slices.ContainsFunc(r.Networks.AllNetworks(), func(m tenancy.Network) bool { return m.Tenant == scope[0] && m.Logical == scope[1] }) {
			// The abandoned member was the last one: no route set is left to refresh.
			continue
		}
		rows, err := r.Networks.TUNSources(scope[0], scope[1])
		if err != nil {
			return err
		}
		for _, row := range rows {
			o := s.Object(row.TunnelKey)
			if row.Tunnel == nil || !o.Present {
				continue
			}
			current, err := network.DecodeTunnel(o.Value)
			if err != nil {
				return ErrCatalog
			}
			t := *row.Tunnel
			t.Lifecycle = current.Lifecycle
			writes[row.TunnelKey], _ = json.Marshal(t)
		}
	}
	for k, v := range writes {
		run.writes[k] = v
	}
	return nil
}

// cleanupRegistries lets go of the managed registry runs the removed server
// owned: the run closes in place of its owner's signatures (Closed.Abandoned),
// its volume consumer and quota reservation return, and the registry's
// volume record and data stay for an explicit adopt. A run with maintenance
// or image builds pending is blocked.
func (p Policy) cleanupRegistries(s state.State, keys map[[32]byte]bool, run *nodeCleanupRun) error {
	book, err := p.Registries(s)
	if err != nil {
		return err
	}
	var v Volumes
	var resources Resources
	loaded := false
	changed := false
	for _, entry := range book.Entries() {
		active := entry.Active
		if active == nil || !keys[active.Owner] {
			continue
		}
		if _, _, done := p.abandonedBy(s, "registry/"+entry.Spec.Key(), active.Generation); done {
			continue
		}
		item := NodeCleanupItem{Kind: "registry-run", Target: entry.Spec.Tenant + "/" + entry.Spec.ID, State: CleanupAbandon}
		if held, e := p.RegistryMaintenancePending(s, entry.Spec.Tenant, entry.Spec.ID); e != nil || held {
			item.State, item.Reason = CleanupBlocked, "REGISTRY_MAINTENANCE: finish or cancel the registry's maintenance first"
			run.items = append(run.items, item)
			continue
		}
		if held, e := p.RegistryImageBuildsPending(s, active.Reference()); e != nil || held {
			item.State, item.Reason = CleanupBlocked, "REGISTRY_BUILDS: image builds of this registry are still pending"
			run.items = append(run.items, item)
			continue
		}
		if !loaded {
			if v, err = p.Volumes(s); err != nil {
				return err
			}
			if run.res != nil {
				resources = *run.res
			} else if resources, err = p.Resources(s); err != nil {
				return err
			}
			loaded = true
		}
		row, ok := v.entries[volumeKey(active.Spec.Volume)]
		if !ok {
			return ErrCatalog
		}
		row.State, err = row.State.ReleaseAbandoned(active.Spec.Volume, active.Consumer)
		if err != nil {
			item.State, item.Reason = CleanupBlocked, "REGISTRY_VOLUME_BUSY: "+err.Error()
			run.items = append(run.items, item)
			continue
		}
		next, err := resources.Quotas.ReleaseRegistryAbandoned(active.Budget.Key, active.Budget.Generation)
		if err != nil {
			item.State, item.Reason = CleanupBlocked, "REGISTRY_BUDGET: "+err.Error()
			run.items = append(run.items, item)
			continue
		}
		resources.Quotas = next
		row.Grants = slices.DeleteFunc(slices.Clone(row.Grants), func(g volumeGrant) bool { return g.Consumer == active.Consumer })
		v.entries[volumeKey(active.Spec.Volume)] = row
		closedRun := *active
		closedRun.Draining, closedRun.Budget.Draining = true, true
		entry.Closed = &RegistryClosure{Run: closedRun, Abandoned: run.at}
		entry.Active = nil
		book.entries[entry.Spec.Key()] = entry
		run.items = append(run.items, item)
		run.abandoned = append(run.abandoned, AbandonedSource{Kind: "registry-run", Key: "registry/" + entry.Spec.Key(), Generation: active.Generation, Revision: max(active.SpecRevision, active.Generation)})
		changed = true
	}
	if !changed {
		return nil
	}
	// The resources checkpoint is written once, with everything this cleanup
	// changed in it: drop what the network step already wrote (a chunked
	// record must not keep keys of the earlier, differently sized one).
	for k := range run.writes {
		if k == ResourcesKey || strings.HasPrefix(k, ResourcesKey+"/") {
			delete(run.writes, k)
		}
	}
	for _, step := range []func() (map[string][]byte, state.Code){
		func() (map[string][]byte, state.Code) { return p.registryCheckpoint(s, book) },
		func() (map[string][]byte, state.Code) { return p.volumeCheckpoint(s, v) },
		func() (map[string][]byte, state.Code) { return p.resourceCheckpoint(s, resources) },
	} {
		writes, code := step()
		if code != state.Applied {
			return ErrCatalog
		}
		for k, value := range writes {
			run.writes[k] = value
		}
	}
	run.res = &resources
	return nil
}

// cleanupClaims lets go of the app records the removed server owned: every
// live inventory claim (task, inputs, ingress, tunnel, bridge, ...) whose
// owner is one of its keys, at the claim's exact generation. The apps keep
// them until they retire them; a retirement then takes this cleanup in
// place of the owner's Gone (retire-abandoned). Retained data (volumes)
// is never deleted: the app's wait for its owner's retain receipt ends, the
// data stays for an explicit adopt. Nothing is written outside the cleanup book.
func (p Policy) cleanupClaims(s state.State, keys map[[32]byte]bool, run *nodeCleanupRun) error {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(apps.entries)) {
		entry := apps.entries[name]
		scope := entry.Inventory.Scope()
		for _, c := range entry.Inventory.Claims() {
			if c.Removed || c.Retained || !keys[c.Step.Owner] || c.Result.Generation == 0 || seen[c.Step.Key] {
				continue
			}
			seen[c.Step.Key] = true
			if _, _, done := p.abandonedBy(s, c.Step.Key, c.Result.Generation); done {
				continue
			}
			item := NodeCleanupItem{Kind: c.Step.Kind, Target: scope.Tenant + "/" + scope.App + " " + c.Step.Key, State: CleanupAbandon}
			if b, held := apps.Binding(deployment.ObjectRef{Key: c.Step.Key, Generation: c.Result.Generation, Revision: c.Result.Revision}); held && (len(b.Grants()) != 0 || len(b.Pins()) != 0 || b.Needs().Lifecycle != nil) {
				item.Reason = "its secret uses, volume pins and lifecycle checker are returned without its server's signature (data stays)"
			}
			run.items = append(run.items, item)
			run.abandoned = append(run.abandoned, AbandonedSource{Kind: c.Step.Kind, Key: c.Step.Key, Generation: c.Result.Generation, Revision: max(c.Result.Revision, c.Result.Generation)})
		}
		// A generation a takeover left behind holds leases like a claim.
		open := entry.Inventory.OpenAbandoned()
		for _, key := range slices.Sorted(maps.Keys(open)) {
			old := open[key]
			if !keys[old.Step.Owner] {
				continue
			}
			if _, _, done := p.abandonedBy(s, key, old.Result.Generation); done {
				continue
			}
			run.items = append(run.items, NodeCleanupItem{Kind: old.Step.Kind, Target: scope.Tenant + "/" + scope.App + " " + key, State: CleanupAbandon})
			run.abandoned = append(run.abandoned, AbandonedSource{Kind: old.Step.Kind, Key: key, Generation: old.Result.Generation, Revision: max(old.Result.Revision, old.Result.Generation)})
		}
	}
	return nil
}

// cleanupKept lists what the removed server left that this cleanup keeps:
// its volumes (data: only an explicit adopt takes them over), and its
// storage roots and quota limits (they follow the node name).
func (p Policy) cleanupKept(s state.State, node string, keys map[[32]byte]bool, run *nodeCleanupRun) error {
	volumes, err := p.Volumes(s)
	if err != nil {
		return err
	}
	for _, v := range volumes.entries {
		current, _ := v.State.Owner()
		if !keys[current.Key] || v.State.Deleted() {
			continue
		}
		scope := v.State.Scope()
		run.items = append(run.items, NodeCleanupItem{Kind: "volume", Target: scope.Tenant + "/" + scope.ID, State: CleanupKept, Reason: "data is never deleted; a node of this name takes it over only by adopt"})
	}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return err
	}
	for _, root := range roots.Roots() {
		if root.Definition.Node == node {
			run.items = append(run.items, NodeCleanupItem{Kind: "storage-root", Target: root.Definition.ID + " " + root.Definition.Path, State: CleanupKept, Reason: "follows the node name"})
		}
	}
	r, err := p.Resources(s)
	if err != nil {
		return err
	}
	for _, limit := range r.Quotas.Limits() {
		if limit.Node != node {
			continue
		}
		target := "node-wide"
		if limit.Tenant != "" {
			target = limit.Tenant
		}
		run.items = append(run.items, NodeCleanupItem{Kind: "quota", Target: target, State: CleanupKept, Reason: "follows the node name"})
	}
	return nil
}

// nodeNameCleaned reports whether an invitation may take the name node. A name
// whose server left the cluster is taken again only after `node cleanup` let
// go of everything blocking in its records ("node cleanup first"); a name
// nobody left is not this function's question.
func (p Policy) nodeNameCleaned(s state.State, d membership.Directory, node string) bool {
	if _, gone := d.GonePhase(node); !gone {
		return true
	}
	plan, _, err := p.nodeCleanupRun(s, node)
	return err == nil && plan.Done
}

func (p Policy) nodeCleanupRun(s state.State, node string) (NodeCleanupPlan, nodeCleanupRun, error) {
	run := nodeCleanupRun{items: []NodeCleanupItem{}, writes: map[string][]byte{}}
	phase, key, keys, err := p.goneServer(s, node)
	if err != nil {
		return NodeCleanupPlan{}, run, err
	}
	book, err := p.NodeCleanups(s)
	if err != nil {
		return NodeCleanupPlan{}, run, err
	}
	run.at = book.Revision + 1
	for _, section := range nodeCleanupSections {
		if err = section.run(p, s, node, keys, &run); err != nil {
			return NodeCleanupPlan{}, run, fmt.Errorf("node cleanup %s: %w", section.name, err)
		}
	}
	plan := NodeCleanupPlan{Schema: 1, Cluster: p.Cluster, Node: node, Key: key, Phase: phase, Expected: book.Revision, Items: run.items, Done: true}
	for _, it := range run.items {
		if it.State != CleanupKept {
			plan.Done = false
		}
	}
	return plan, run, nil
}

// PlanNodeCleanup is what `sfcli node cleanup NODE` would do now (system
// administrator). It changes nothing.
func (p Policy) PlanNodeCleanup(s state.State, session access.Session, at int64, q NodeCleanupQuery) (NodeCleanupPlan, error) {
	current, err := p.Current(s)
	if err != nil {
		return NodeCleanupPlan{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return NodeCleanupPlan{}, err
	}
	if !lifecycle.ValidID(q.Node) || c.AuthorizeSession(session, current.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil {
		return NodeCleanupPlan{}, access.ErrDenied
	}
	plan, _, err := current.nodeCleanupRun(s, q.Node)
	return plan, err
}

func (p Policy) reduceNodeCleanup(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind == state.ModuleWindow {
		return p.reduceStorage(s, cmd)
	}
	if cmd.Kind != state.Module || cmd.Key != NodeCleanupsKey {
		return nil, state.Invalid
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(c, cmd, false)
	if err != nil || op.Change.Action != NodeCleanupAction {
		return nil, state.Invalid
	}
	if authorizeCluster(p, s, c, op) != nil {
		return nil, state.Forbidden
	}
	var q NodeCleanupChange
	if canonical(op.Change.Payload, &q) != nil || !lifecycle.ValidID(q.Node) {
		return nil, state.Invalid
	}
	book, err := p.NodeCleanups(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Expected != book.Revision {
		return nil, state.ConditionFailed
	}
	plan, run, err := p.nodeCleanupRun(s, q.Node)
	if err != nil || plan.Key != q.Key {
		return nil, state.ConditionFailed
	}
	if len(run.abandoned) == 0 {
		return state.Refuse("the node has nothing to clean up")
	}
	next := NodeCleanupBook{Revision: book.Revision + 1, Dropped: book.Dropped, Records: append(slices.Clone(book.Records), NodeCleanup{Origin: op, Node: q.Node, Key: q.Key, At: uint64(max(op.At, 0)), Abandoned: run.abandoned})}
	next, raw, ok := p.fitNodeCleanups(s, next)
	if !ok {
		return state.Refuse("the cleanup records are full of cleanups something still waits on")
	}
	writes, code := writeCheckpoint(s, NodeCleanupsKey, p.Cluster, p.TrustRoot, next.Revision, raw)
	if code != state.Applied {
		return nil, code
	}
	for k, v := range run.writes {
		writes[k] = v
	}
	return writes, state.Applied
}

// admitNodeCleanupPatch admits a cleanup's writes outside its own book:
// exactly the records the same reduction lets go (resources, the apps address
// authority, the abandoned network sources, registry runs and their volume
// consumers), nothing else.
func (p Policy) admitNodeCleanupPatch(s state.State, cmd state.Command, keys []string) bool {
	writes, code := p.reduceNodeCleanup(s, cmd)
	if code != state.Applied {
		return false
	}
	related := 0
	for k := range writes {
		if k != NodeCleanupsKey && !strings.HasPrefix(k, NodeCleanupsKey+"/") {
			related++
		}
	}
	if related != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := writes[k]; !ok {
			return false
		}
		if k != RegistriesKey && !strings.HasPrefix(k, RegistriesKey+"/") && k != VolumesKey && !strings.HasPrefix(k, VolumesKey+"/") && k != ResourcesKey && !strings.HasPrefix(k, ResourcesKey+"/") && k != AppsKey && !strings.HasPrefix(k, AppsKey+"/") && !strings.HasPrefix(k, tenancy.ManagedNetworkSourcePrefix) {
			return false
		}
	}
	return true
}

// nodeCleanupBook is the NodeCleanupsKey Raft book (see book.go).
var nodeCleanupBook = Book{
	Key:       NodeCleanupsKey,
	Actions:   []string{NodeCleanupAction},
	Reduce:    Policy.reduceNodeCleanup,
	Authorize: authorizeCluster,
	Events:    rootEvents(nodeCleanupEvents),
}

func nodeCleanupEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, err := p.NodeCleanups(before)
	if err != nil {
		return err
	}
	next, err := p.NodeCleanups(after)
	if err != nil || len(next.Records) <= len(old.Records) {
		return err
	}
	last := next.Records[len(next.Records)-1]
	d := eventlog.Detail{Operation: last.Origin.RequestID}
	eventReason(&d, last.Origin)
	emit("node-cleaned-up", "node", eventlog.Target{Node: last.Node}, d)
	return nil
}

// fitNodeCleanups lets the oldest settled records go until the book fits
// its record and size limits, and returns its stored bytes. It reports
// false when the oldest record is not settled yet (records leave in order,
// so revisions stay Dropped+i+1).
func (p Policy) fitNodeCleanups(s state.State, next NodeCleanupBook) (NodeCleanupBook, []byte, bool) {
	for {
		raw, err := json.Marshal(nodeCleanupCheckpoint{Schema: 1, Cluster: p.Cluster, Book: next})
		if err == nil && len(raw) <= 4<<20 && len(next.Records) <= maxNodeCleanups {
			return next, raw, true
		}
		if err != nil || len(next.Records) < 2 || !p.nodeCleanupSettled(s, next.Records[0]) {
			return next, nil, false
		}
		next.Records, next.Dropped = next.Records[1:], next.Dropped+1
	}
}

// nodeCleanupSettled reports that nothing can ask abandonedBy about any
// source r let go, so r may leave the book. Network members and sources
// are history only. A registry run is settled once its registry has no
// active run of that generation; an app object once no app holds a claim
// or a retirement target of that key and generation.
func (p Policy) nodeCleanupSettled(s state.State, r NodeCleanup) bool {
	var registries *Registries
	var apps *Apps
	for _, a := range r.Abandoned {
		switch a.Kind {
		case "network-member", "bridge", "tun":
			continue
		case "registry-run":
			if registries == nil {
				book, err := p.Registries(s)
				if err != nil {
					return false
				}
				registries = &book
			}
			for _, entry := range registries.Entries() {
				if "registry/"+entry.Spec.Key() == a.Key && entry.Active != nil && entry.Active.Generation == a.Generation {
					return false
				}
			}
		default:
			if apps == nil {
				book, err := p.readOnlyApps(s)
				if err != nil {
					return false
				}
				apps = &book
			}
			for _, entry := range apps.entries {
				for _, c := range entry.Inventory.Claims() {
					if c.Step.Key == a.Key && c.Result.Generation == a.Generation && !c.Removed {
						return false
					}
				}
				if t, ok := retirementTarget(entry.Inventory, a.Key); ok && t.Original.Result.Generation == a.Generation {
					return false
				}
			}
		}
	}
	return true
}
