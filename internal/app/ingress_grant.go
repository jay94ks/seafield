// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/permit"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The ingress backend grant, owner side (devel/design placement-ingress 2b,
// 2c, 2d). A gateway node placed for an app slot is not a member of the app
// network. Its ingress asks the node that runs a backend's task, over SFCP
// IngressConnect, for one connection to that backend. The owner judges the
// request from what Raft decided and what it runs now:
//
//   - Raft: the tree's explicit Placement of the slot (which nodes), the
//     slot's app target, and the ingress goal that lists the backend and its
//     generation, owned by the task's node.
//   - live: the owner's own table of those decisions that are in force now
//     (backendGrants), rebuilt per entry as the tasks run and stop; an entry
//     is gone with its backend. Nothing is stored and no whole spec is
//     compared at a revision.
//
// The requester is the session's authenticated member (its node id comes
// from the session, never from the request). A request names a backend by
// (ingress key, service, task, generation), never by an address; the
// address stays here. A Placement that names no node (any node) or none at
// all grants nothing: a gateway must be named.

// grantRequest is the JSON of one IngressConnect request.
type grantRequest struct {
	Schema     uint8
	Key        string
	Service    string
	Task       string
	Generation uint64
	// Datagram asks for the backend's udp side: the owner dials udp to the
	// same address and the stream carries length-framed datagrams
	// (grant_datagram.go). The same check decides it as for a tcp connect.
	Datagram bool `json:",omitempty"`
}

// grantReply is the answer; Code is empty when the stream carries the
// connection.
type grantReply struct {
	Code string `json:",omitempty"`
}

const (
	grantDenied     = "denied"      // not placed, or no such live backend: one answer for both
	grantOff        = "grant-off"   // the cluster has not turned the feature on
	grantDialFailed = "dial-failed" // the backend did not accept
	maxGrantRequest = 1 << 10
	// grantTableMaxAge is how long a table may go unrefreshed (a stalled
	// managed pass) before it grants nothing: a backend that drained since
	// must not be reachable on a stale row.
	grantTableMaxAge = 30 * time.Second
	grantDialLimit   = 5 * time.Second
)

type grantBackendKey struct {
	key, service, task string
	generation         uint64
}

type grantBackend struct {
	to netip.AddrPort
	// reach are the entry keys a node must hold to connect: the entries that
	// point at this backend's service, then the ones that point at the whole
	// app. One judge for every gateway (next-version/gateway-role.md).
	reach []string
}

// grantTable is one consistent snapshot of what may be connected to.
type grantTable struct {
	// placed is, per app, the key each placed node currently holds in the
	// committed membership (entry.CurrentPeer()); a node whose entry is not a
	// current member is absent.
	placed   permit.Holders[sfcp.Identity]
	backends map[grantBackendKey]grantBackend
	at       time.Time
	// listed is, per row the listener lists or still holds, what this node
	// granted it by while it was listed.
	listed map[rowKey]grantKind
}

// grantKind says whether a row was granted by a domain entry, a tcp/udp seat,
// or both.
type grantKind struct{ domain, seat bool }

// heldRows are the rows a listener just dropped, with what the table before
// this one granted them by.
type heldRows struct {
	rows    []ownedBackend
	granted map[rowKey]grantKind
}

// backendGrants holds the table and the placement cache.
type backendGrants struct {
	table atomic.Pointer[grantTable]
	mu    sync.Mutex
	rev   uint64
	// portsRev is the port permit book the placement was read with.
	portsRev uint64
	apps     grantReach
}

// grantReach is what the committed tree says about who may reach what, per
// entry (the app an entry points at, and its service when it names one):
// the nodes of the slot's Placement, and whether the slot and the entry are
// on. ownerNode names the node a goal's owner key belongs to now or before an
// identity rotation; with it the node that runs a listener reaches the
// backends of the entries that target it (the app.yaml line's `node`).
type grantReach struct {
	placed map[string]map[string]bool
	active map[string]bool
	// activeL4 is the same for the entries of tcp/udp seats. Their permit is
	// the port grant (checked when this is built), not the gateway record, so
	// roleOff does not apply to them: a node used only for tcp/udp or VPN has
	// both gateways off and still serves its seats.
	activeL4 map[string]bool
	// shut are the entries that are switched off or not permitted: the entry
	// or its slot is off, the host was taken back, the port grant revoked.
	shut map[string]bool
	// switchedOff are the entries that are shut only because the entry or
	// its slot is switched off: still permitted, so the listener node may
	// still check the backends it lists.
	switchedOff map[string]bool
	// roleOff says that the committed gateway record of node switches both of
	// its gateways off: it serves no ingress, so it reaches no backend. A node
	// with no record is not judged (node.yaml, which only that node knows).
	roleOff   func(node string) bool
	ownerNode func(owner [32]byte) (string, bool)
}

// appOn says whether any domain entry, or any tcp/udp seat, of the app is on.
func (r grantReach) appOn(tenant, app string) (domain, seat bool) {
	prefix := entryKey(tenant, app, "")
	on := func(set map[string]bool) bool {
		for k, v := range set {
			if v && strings.HasPrefix(k, prefix) {
				return true
			}
		}
		return false
	}
	return on(r.active), on(r.activeL4)
}

func entryKey(tenant, app, service string) string { return tenant + "\x00" + app + "\x00" + service }

// byApp is the placed nodes per tenant "\x00" app, whatever the service.
func (r grantReach) byApp() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for k, nodes := range r.placed {
		app := k[:strings.LastIndex(k, "\x00")]
		if out[app] == nil {
			out[app] = map[string]bool{}
		}
		for n := range nodes {
			out[app][n] = true
		}
	}
	return out
}

// grantPlacement reads the tree: the nodes explicitly placed for each entry's
// target, and the entries that are on.
func grantPlacementFor(t tree.Tree, ports tree.PortGrants) grantReach {
	out := grantReach{placed: map[string]map[string]bool{}, active: map[string]bool{}, activeL4: map[string]bool{}, shut: map[string]bool{}, switchedOff: map[string]bool{}}
	view := tree.Build(t)
	for id, slot := range t.Slots {
		// A slot that lost its place (the host was taken back, a pending
		// host) opens no backend path either: the app keeps running.
		permitted, _ := view.Permitted(id)
		shut := slot.Off || !permitted
		revoked := !permitted
		places := view.SlotPlacement(id)
		// A tcp or udp seat has no domain: its permit is the port grant. A
		// revoked grant stops the seat, and its backends with it.
		l4 := slot.Address.L4()
		if a := slot.Address; l4 && (len(a.Ports) != 1 || ports == nil || !ports.Allows(slot.Owner.Tenant, a.Node, a.Ports[0])) {
			shut, revoked = true, true
		}
		for _, e := range slot.Entries {
			tenant, app, ok := ingressTreeTarget(e.Target)
			if !ok {
				continue
			}
			k := entryKey(tenant, app, e.Target.Service)
			if shut || e.Off {
				out.shut[k] = true
				if !revoked {
					out.switchedOff[k] = true
				}
				continue
			}
			if l4 {
				out.activeL4[k] = true
			} else {
				out.active[k] = true
			}
			for _, pl := range places {
				if pl.Node == "" {
					continue
				}
				if out.placed[k] == nil {
					out.placed[k] = map[string]bool{}
				}
				out.placed[k][pl.Node] = true
			}
		}
	}
	return out
}

// buildGrantTable lists the live backends this node owns that a gateway may
// reach, from the ingress goals the projection carries. A node reaches the
// backends of an entry that is on when it is in the slot's Placement or runs
// the listener the entry targets; either way only under the key its committed
// entry holds now. A draining backend stays listed for as long as the
// projection carries it: a gateway hears that it drains a moment after this
// node and may still send to it, and it is stopped only once the listeners
// report it drained.
func buildGrantTable(reach grantReach, nodeKey func(node string) (sfcp.Identity, bool), p control.ResourceProjection, self [32]byte, now time.Time, held ...heldRows) *grantTable {
	t := &grantTable{placed: permit.Holders[sfcp.Identity]{}, backends: map[grantBackendKey]grantBackend{}, at: now, listed: map[rowKey]grantKind{}}
	off := func(node string) bool { return reach.roleOff != nil && reach.roleOff(node) }
	for entry, nodes := range reach.placed {
		for node := range nodes {
			if off(node) {
				continue
			}
			if k, ok := nodeKey(node); ok {
				t.placed.Add(entry, node, k)
			}
		}
	}
	owned := ownedBackends(p, self)
	listed := len(owned)
	granted := map[rowKey]grantKind{}
	for _, h := range held {
		owned = append(owned, h.rows...)
		maps.Copy(granted, h.granted)
	}
	for at, o := range owned {
		b := o.Backend
		if b.Suspended || !b.Address.IsValid() || b.Port == 0 {
			continue
		}
		keys := []string{entryKey(o.Tenant, o.App, routeService(o.Service)), entryKey(o.Tenant, o.App, "")}
		row := rowKey{o.Gateway, o.Key, o.Service, b.Task, b.Generation}
		allowed := false
		var domain, seat bool
		if at < listed {
			for _, k := range keys {
				for node := range reach.placed[k] {
					if !off(node) {
						allowed = true
					}
				}
			}
			// The node that runs the listener holds only the exact entry (the
			// service this goal lists), never the whole-app key: a whole-app
			// entry being on lets it in, it does not hand it the backends
			// another node's goal lists. Whole-app holders come from
			// Placement alone. Domain entries and passthrough seats follow the
			// gateway record (a node with both gateways off serves none);
			// tcp/udp seats do not.
			domain, seat = reach.active[keys[0]] || reach.active[keys[1]], reach.activeL4[keys[0]] || reach.activeL4[keys[1]]
			if domain || seat {
				t.listed[row] = grantKind{domain, seat}
			}
		} else {
			// A row the listener just dropped is reached by the listener node
			// alone, by what granted it while it was listed: not when an entry
			// of its service is shut, and only while the app has one on.
			was, ok := granted[row]
			appDomain, appSeat := reach.appOn(o.Tenant, o.App)
			if !ok || reach.shut[keys[0]] || reach.shut[keys[1]] || !appDomain && !appSeat {
				continue
			}
			t.listed[row] = was
			domain, seat = was.domain, was.seat
			keys = []string{keys[0] + "\x00held"}
		}
		if (domain || seat) && reach.ownerNode != nil {
			if node, ok := reach.ownerNode(o.Gateway); ok && (seat || !off(node)) {
				if key, ok := nodeKey(node); ok {
					t.placed.Add(keys[0], node, key)
					allowed = true
				}
			}
		}
		// A deploy finishes on the health check of the backends the listener
		// node lists, also while an entry is switched off. No request is
		// routed there.
		if !allowed && at < listed && (reach.switchedOff[keys[0]] || reach.switchedOff[keys[1]]) && reach.ownerNode != nil {
			if node, ok := reach.ownerNode(o.Gateway); ok && !off(node) {
				if key, ok := nodeKey(node); ok {
					t.placed.Add(keys[0], node, key)
					allowed = true
				}
			}
		}
		if !allowed {
			continue
		}
		t.backends[grantBackendKey{o.Key, o.Service, b.Task, b.Generation}] = grantBackend{to: netip.AddrPortFrom(b.Address, b.Port), reach: keys}
	}
	return t
}

// allows is the one check: the requester is the node placed for the
// backend's app under the key its committed entry holds now (the session's
// peer key must equal entry.CurrentPeer(), a node id alone proves nothing),
// and the backend is one of this node's live ones in a table that is fresh.
func (t *grantTable) allows(node string, key sfcp.Identity, q grantRequest, now time.Time) (netip.AddrPort, bool) {
	to, why := t.decide(node, key, q, now)
	return to, why == ""
}

// decide is allows with the reason for a refusal ("" when allowed).
func (t *grantTable) decide(node string, key sfcp.Identity, q grantRequest, now time.Time) (netip.AddrPort, string) {
	if why := permit.Fresh(t.at, now, grantTableMaxAge); why != "" {
		return netip.AddrPort{}, why
	}
	b, ok := t.backends[grantBackendKey{q.Key, q.Service, q.Task, q.Generation}]
	if !ok {
		return netip.AddrPort{}, "not a live backend of this node (key, service, task or generation unknown)"
	}
	// The reason of the entry the node holds (a wrong key says so) wins over
	// the one of an entry it does not hold at all.
	var reason string
	for _, k := range b.reach {
		why := t.placed.Check(permit.BackendStream, k, node, key)
		if why == "" {
			return b.to, ""
		}
		if _, held := t.placed[k][node]; held || reason == "" {
			reason = why
		}
	}
	return netip.AddrPort{}, reason
}

// reconcileBackendGrants is the module step that keeps the table fresh: it
// reads the committed state itself, so it runs on every node whatever the
// managed pass does.
func (r *Runtime) reconcileBackendGrants(_ context.Context, v cluster.View) error {
	borrowed, err := r.controlPolicy.ReadProjection(v.State)
	if err != nil {
		return err
	}
	r.refreshBackendGrants(v, *borrowed)
	return nil
}

// refreshBackendGrants rebuilds the table from the committed tree and the
// resource projection of this pass.
func (r *Runtime) refreshBackendGrants(v cluster.View, p control.ResourceProjection) {
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressBackendGrantV1) {
		logsub.Changed(logsub.Ingress, "grant-table", "no table: not every member has the backend-grant feature")
		r.grants.table.Store(nil)
		return
	}
	book, err := r.controlPolicy.IngressTree(v.State)
	if err != nil {
		// Keep the table of the last good pass.
		logsub.Changed(logsub.Ingress, "grant-table", "table kept as it was: the ingress tree cannot be read: %v", err)
		return
	}
	ports, err := r.controlPolicy.PortPermits(v.State)
	if err != nil {
		logsub.Changed(logsub.Ingress, "grant-table", "table kept as it was: the port permit book cannot be read: %v", err)
		return
	}
	g := &r.grants
	g.mu.Lock()
	if g.apps.placed == nil || g.rev != book.Revision || g.portsRev != ports.Revision {
		g.apps, g.rev, g.portsRev = grantPlacementFor(book.Tree, ports), book.Revision, ports.Revision
	}
	placed := g.apps
	g.mu.Unlock()
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		logsub.Changed(logsub.Ingress, "grant-table", "table kept as it was: the members cannot be read: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Ingress, "grant-table")
	nodeKey := func(node string) (sfcp.Identity, bool) {
		entry, ok := members.Entry(node)
		if !ok {
			return sfcp.Identity{}, false
		}
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil || !members.MemberKey(key) {
			return sfcp.Identity{}, false
		}
		return sfcp.Identity(key), true
	}
	mgmt, err := r.controlPolicy.IngressManagement(v.State)
	if err != nil {
		logsub.Changed(logsub.Ingress, "grant-table", "table kept as it was: the ingress management book cannot be read: %v", err)
		return
	}
	placed.roleOff = gatewaysOff(mgmt)
	index := nodeIndex(members)
	placed.ownerNode = func(owner [32]byte) (string, bool) { n, ok := index[owner]; return n, ok }
	self := r.commandIdentity().Public
	held := heldRows{rows: r.heldBackends(v.State, p, self)}
	if before := r.grants.table.Load(); before != nil {
		held.granted = before.listed
	}
	r.grants.table.Store(buildGrantTable(placed, nodeKey, p, self, time.Now(), held))
}

// serveIngressConnect answers SFCP purpose 28 for members.
func (r *Runtime) serveIngressConnect() error {
	r.Mesh.OnIngressRecheck(r.ingressRecheck)
	return r.Mesh.OnIngressConnect(r.ingressConnect)
}

// ingressRecheck judges a connection that is open already, when the path it
// rides resumes; a non-empty result ends it.
func (r *Runtime) ingressRecheck(s *sfcp.Session, raw []byte) string {
	peer := r.currentPeer(s)
	var q grantRequest
	if !peer.Member || peer.ID == "" || len(raw) > maxGrantRequest || json.Unmarshal(raw, &q) != nil || q.Schema != 1 {
		return "not a member request"
	}
	t := r.grants.table.Load()
	if t == nil {
		return "this node has no grant table"
	}
	_, why := t.decide(peer.ID, peer.Key, q, time.Now())
	return why
}

func (r *Runtime) ingressConnect(ctx context.Context, s *sfcp.Session, raw []byte) (io.ReadWriteCloser, []byte, error) {
	peer := r.currentPeer(s)
	var q grantRequest
	if !peer.Member || peer.ID == "" || len(raw) > maxGrantRequest || json.Unmarshal(raw, &q) != nil || q.Schema != 1 {
		logsub.Changed(logsub.Ingress, "grant-connect/"+peer.ID, "refused: not a member request (member %v, %d bytes)", peer.Member, len(raw))
		return nil, nil, sfcp.ErrAdmission
	}
	// A refusal logs when its reason changes for the same requester and
	// backend; an allowed connect forgets it, so the next refusal logs again.
	logKey := "grant-connect/" + peer.ID + "/" + q.Key
	refuse := func(code, why string) (io.ReadWriteCloser, []byte, error) {
		logsub.Changed(logsub.Ingress, logKey, "refused (%s): %s", code, why)
		b, _ := json.Marshal(grantReply{Code: code})
		return nil, b, nil
	}
	t := r.grants.table.Load()
	if t == nil {
		return refuse(grantOff, "this node has no grant table (feature off or no pass yet)")
	}
	to, why := t.decide(peer.ID, peer.Key, q, time.Now())
	if why != "" {
		return refuse(grantDenied, why)
	}
	dialer := net.Dialer{Timeout: grantDialLimit, KeepAlive: -1}
	if q.Datagram {
		conn, err := dialer.DialContext(ctx, "udp", to.String())
		if err != nil {
			return refuse(grantDialFailed, "dial udp "+to.String()+": "+err.Error())
		}
		logsub.ClearChanged(logsub.Ingress, logKey)
		ok2, _ := json.Marshal(grantReply{})
		return newDatagramBridge(conn), ok2, nil
	}
	conn, err := dialer.DialContext(ctx, "tcp", to.String())
	if err != nil {
		return refuse(grantDialFailed, "dial "+to.String()+": "+err.Error())
	}
	logsub.ClearChanged(logsub.Ingress, logKey)
	ok2, _ := json.Marshal(grantReply{})
	return conn, ok2, nil
}

// nodeIndex maps every key a full member holds, now or before an identity
// rotation, to its node (a goal keeps the owner key it was planned under until
// it is planned again). Built once per refresh.
func nodeIndex(d membership.Directory) map[[32]byte]string {
	out := map[[32]byte]string{}
	for _, e := range d.Entries {
		if !membership.FullMember(e) {
			continue
		}
		if raw, err := hex.DecodeString(e.Peer.Key); err == nil && len(raw) == 32 {
			out[[32]byte(raw)] = e.Peer.ID
		}
		for _, row := range e.Keys {
			out[row.Proof.Old], out[row.Proof.New] = e.Peer.ID, e.Peer.ID
		}
	}
	return out
}

// gatewaysOff says which nodes the committed gateway records switch off
// entirely (no external and no local gateway). No record says nothing.
func gatewaysOff(b control.IngressManagement) func(node string) bool {
	return func(node string) bool {
		rec, found := b.NodeGateways(node)
		return found && !rec.Configuration.External.Enabled && !rec.Configuration.Local.Enabled
	}
}

// routeService is the compose service of a goal's service id. A goal with
// routes names its services "service:port" (deployment/goal_ingress.go), while
// the tree's entry names the service alone.
func routeService(id string) string {
	if i := strings.IndexByte(id, ':'); i >= 0 {
		return id[:i]
	}
	return id
}
