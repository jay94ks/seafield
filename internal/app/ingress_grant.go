// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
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
	to  netip.AddrPort
	app string // tenant "\x00" app
	// via is the key of the gateway-only node that owns the ingress goal
	// listing this backend (Spec.ViaGrant): the committed goal itself, not a
	// tree Placement, names that gateway. Zero for every other backend.
	via sfcp.Identity
}

// grantTable is one consistent snapshot of what may be connected to.
type grantTable struct {
	// placed is, per app, the key each placed node currently holds in the
	// committed membership (entry.CurrentPeer()); a node whose entry is not a
	// current member is absent.
	placed   permit.Holders[sfcp.Identity]
	backends map[grantBackendKey]grantBackend
	at       time.Time
}

// backendGrants holds the table and the placement cache.
type backendGrants struct {
	table atomic.Pointer[grantTable]
	mu    sync.Mutex
	rev   uint64
	apps  map[string]map[string]bool
}

// grantPlacement is the nodes explicitly placed for each app's slots.
func grantPlacement(t tree.Tree) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	view := tree.Build(t)
	for id, slot := range t.Slots {
		if slot.Off {
			continue
		}
		places := view.SlotPlacement(id)
		for _, e := range slot.Entries {
			if e.Off {
				continue
			}
			tenant, app, ok := ingressTreeTarget(e.Target)
			if !ok {
				continue
			}
			for _, pl := range places {
				if pl.Node == "" {
					continue
				}
				k := tenant + "\x00" + app
				if out[k] == nil {
					out[k] = map[string]bool{}
				}
				out[k][pl.Node] = true
			}
		}
	}
	return out
}

// buildGrantTable lists the live backends this node owns that a placed
// gateway may reach, from the ingress goals the projection carries.
func buildGrantTable(placed map[string]map[string]bool, nodeKey func(node string) (sfcp.Identity, bool), p control.ResourceProjection, self [32]byte, now time.Time) *grantTable {
	t := &grantTable{placed: permit.Holders[sfcp.Identity]{}, backends: map[grantBackendKey]grantBackend{}, at: now}
	for app, nodes := range placed {
		for node := range nodes {
			if k, ok := nodeKey(node); ok {
				t.placed.Add(app, node, k)
			}
		}
	}
	for _, o := range ownedBackends(p, self) {
		app := o.Tenant + "\x00" + o.App
		b := o.Backend
		if len(placed[app]) == 0 && !o.ViaGrant || b.Suspended || b.Draining || !b.Address.IsValid() || b.Port == 0 {
			continue
		}
		gb := grantBackend{to: netip.AddrPortFrom(b.Address, b.Port), app: app}
		if o.ViaGrant {
			gb.via = sfcp.Identity(o.Gateway)
		}
		t.backends[grantBackendKey{o.Key, o.Service, b.Task, b.Generation}] = gb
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
	if b.via != (sfcp.Identity{}) && key == b.via {
		return b.to, ""
	}
	if why := t.placed.Check(permit.BackendStream, b.app, node, key); why != "" {
		return netip.AddrPort{}, why
	}
	return b.to, ""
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
	g := &r.grants
	g.mu.Lock()
	if g.apps == nil || g.rev != book.Revision {
		g.apps, g.rev = grantPlacement(book.Tree), book.Revision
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
	r.grants.table.Store(buildGrantTable(placed, nodeKey, p, r.commandIdentity().Public, time.Now()))
}

// serveIngressConnect answers SFCP purpose 28 for members.
func (r *Runtime) serveIngressConnect() error {
	return r.Mesh.OnIngressConnect(r.ingressConnect)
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
