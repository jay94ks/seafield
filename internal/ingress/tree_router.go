// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
)

// The ingress tree routes; the app ingress Specs keep their backends
// (handoff/ingress-tree/runtime-plan.md, P1). Where the tree knows a host
// on a listener port, the tree answers and the Spec's Routes are not read
// (tech lead decision 2); elsewhere the Spec's own table still routes.

// TreeTargetResolver names the Spec (tenant, app) that serves an entry's
// target. It is the caller's: the ingress package does not know how a
// standalone container or a cluster app names its Spec.
type TreeTargetResolver func(tree.Target) (tenant, app string, ok bool)

// ServiceSource is what a Spec Service serves: the app service and port it
// was resolved from. It is computed with the Spec on the node and lets a
// tree target find its Service.
type ServiceSource struct {
	Service string `json:",omitempty"`
	Port    uint16 `json:",omitempty"`
}

type treeRouter struct {
	revision uint64
	view     *tree.View
	appOf    TreeTargetResolver
	// next rotates each slot's entries; inflight counts each entry's
	// requests (least-request). Node memory only.
	next     map[string]*atomic.Uint64
	inflight map[string]*atomic.Int64
	// routables are the compiled Routable nodes by node ID.
	routables map[string]compiledRoutable
	// hiddenViews caches the tree without one slot (withoutPending).
	hiddenViews sync.Map
}

// SetTree installs revision of the tree for routing. The gate is not
// opened here: see OpenTree.
func (m *Manager) SetTree(revision uint64, t tree.Tree, appOf TreeTargetResolver) {
	r := &treeRouter{revision: revision, view: tree.Build(t), appOf: appOf, next: map[string]*atomic.Uint64{}, inflight: map[string]*atomic.Int64{}}
	r.routables = compileRoutables(r.view)
	for id, s := range t.Slots {
		r.next[id] = new(atomic.Uint64)
		for _, e := range s.Entries {
			r.inflight[id+"\x00"+e.ID] = new(atomic.Int64)
		}
	}
	// The remembered target is per slot address: a path taken out and put back
	// (a new slot ID) keeps it.
	addresses := make(map[string]bool, len(t.Slots))
	for _, slot := range t.Slots {
		addresses[slot.Address.String()] = true
	}
	m.treeLast.Range(func(k, _ any) bool {
		if !addresses[k.(string)] {
			m.treeLast.Delete(k)
		}
		return true
	})
	m.noteUnpermitted(m.tree.Load(), r, t)
	m.tree.Store(r)
	m.markTreeReady()
	m.gatewayMu.Lock()
	for _, g := range m.gateways {
		g.mu.Lock()
		g.ensureTreeListenerLocked()
		g.mu.Unlock()
	}
	gateways := make([]*sharedGateway, 0, len(m.gateways))
	for _, g := range m.gateways {
		gateways = append(gateways, g)
	}
	m.gatewayMu.Unlock()
	m.pruneCertificates(func(name string) bool {
		for _, g := range gateways {
			if g.treeKnowsHost(name) {
				return true
			}
		}
		return false
	})
}

// noteUnpermitted logs each slot that lost its permit once per reason, and
// forgets the ones that are permitted again (the next loss logs again).
func (m *Manager) noteUnpermitted(prev, next *treeRouter, t tree.Tree) {
	now := next.view.Unpermitted()
	for id, why := range now {
		logsub.Changed(logsub.Ingress, "permit/"+id, "ingress slot %s is not served: %s", t.Slots[id].Address.String(), why)
	}
	if prev == nil {
		return
	}
	for id := range prev.view.Unpermitted() {
		if _, still := now[id]; !still {
			logsub.ClearChanged(logsub.Ingress, "permit/"+id)
		}
	}
}

// TreeRevision is the installed tree revision (0 before any).
func (m *Manager) TreeRevision() uint64 {
	if r := m.tree.Load(); r != nil {
		return r.revision
	}
	return 0
}

// OpenTree lets tree hosts take traffic; CloseTree answers them 503. A
// node starts closed and opens once its applied report for the latest
// revision is in (tech lead decision 4), and closes again while it catches
// up after losing the cluster. Hosts the tree does not know are not gated.
func (m *Manager) OpenTree() {
	m.treeOpen.Store(true)
	m.markTreeReady()
}

func (m *Manager) CloseTree() { m.treeOpen.Store(false) }

// TreeOpen reports the gate.
func (m *Manager) TreeOpen() bool { return m.treeOpen.Load() }

// treeOwns reports whether the tree answers this match: it reached a
// Routable, a slot or a port group of an endpoint host. Anything else has
// no route (404).
func treeOwns(m tree.Match) bool {
	return m.Routable != "" || m.Slot != "" || m.Port != ""
}

// gatewayPort is the listener port of the gateway.
func (g *sharedGateway) gatewayPort() uint16 {
	a, err := netip.ParseAddrPort(g.definition.Address)
	if err != nil {
		return 0
	}
	return a.Port()
}

// treeKnowsHost reports whether the installed tree has a host point for
// name on this gateway's port: the TLS handshake admits only those names.
func (g *sharedGateway) treeKnowsHost(name string) bool {
	rt := g.manager.tree.Load()
	h, ok := host(name)
	if rt == nil || !ok {
		return false
	}
	m := rt.view.Match(h, g.gatewayPort(), "/")
	return treeOwns(m) && g.placed(rt, m) && rt.hostOpen(g.manager, m, g.kind)
}

// placed reports whether this node and gateway serve the match
// (tree.View.Placed, the judgment the certificate key read uses too).
func (g *sharedGateway) placed(rt *treeRouter, m tree.Match) bool {
	node := ""
	if self := g.manager.self.Load(); self != nil {
		node = *self
	}
	return rt.view.Placed(m, node, g.kind)
}

// treeActive reports whether the installed tree serves any slot, a registered
// domain, or a Routable other than the ACME reservation (a registry alone
// still needs its port). A domain alone is enough: its names answer with
// their certificate and the cluster error page before any app is routed.
func (m *Manager) treeActive() bool {
	r := m.tree.Load()
	if r == nil {
		return false
	}
	if len(r.view.SlotParent) != 0 || len(r.view.Domains) != 0 {
		return true
	}
	for _, c := range r.routables {
		if c.kind.Family() != tree.KindACME.Family() {
			return true
		}
	}
	return false
}

// ensureTreeListenerLocked opens the gateway listener for the tree when no
// Spec binding opened it (a tree that sends to apps whose Specs share no
// listener here still needs the port).
func (g *sharedGateway) ensureTreeListenerLocked() {
	if g.listener != nil || !g.manager.treeActive() {
		return
	}
	if e := g.startLocked(); e != nil {
		g.failure = "listener-bind-failed"
		g.manager.emit(Event{Kind: "ingress-listener-down", Gateway: g.kind})
		return
	}
	g.manager.emit(Event{Kind: "ingress-listener-up", Gateway: g.kind})
}

// serveTree answers the request when the tree owns (host, port). It
// reports false to leave the request to the Spec routes. Order: the
// reserved ACME place, the gate, the TLS authority, a port's upgrade
// redirect, then the path (off and holds, a Routable or the slot), with
// error rules over what answered.
func (g *sharedGateway) serveTree(w http.ResponseWriter, r *http.Request, name string) bool {
	rt := g.manager.tree.Load()
	if rt == nil {
		return false
	}
	port := g.gatewayPort()
	match := rt.view.Match(name, port, r.URL.Path)
	// A new server's enrollment is the node's own answer, not the app's: it
	// comes ahead of the slot's off state, maintenance, holds and apps.
	if strings.HasPrefix(r.URL.Path, NodeEnrollPath) && treeOwns(match) && g.placed(rt, match) {
		g.serveNodeEnroll(w, r, rt, match, name, port)
		return true
	}
	// A path another node or gateway is placed on is no route here (404).
	if !treeOwns(match) || !g.placed(rt, match) || match.Slot != "" && !rt.slotOpen(g.manager, rt.view.Tree().Slots[match.Slot], g.kind) {
		return false
	}
	if match.Slot != "" {
		match = g.withoutPending(rt, match, name, port, r.URL.Path)
	}
	x := &treeExchange{g: g, rt: rt, match: match, name: name, port: port}
	if match.Routable != "" && rt.routables[match.Routable].kind.Family() == tree.KindACME.Family() {
		// Renewals answer during maintenance: ahead of the gate, the
		// upgrade, off, holds and error rules (#1159).
		x.routable(w, r, true)
		return true
	}
	if !g.manager.treeOpen.Load() {
		unavailable(w, r, "ingress tree not applied")
		return true
	}
	if !g.authority(w, r, rt, match, name, port) {
		return true
	}
	if to, ok := rt.upgrade(match, port, r, name); ok {
		http.Redirect(w, r, to, http.StatusPermanentRedirect)
		return true
	}
	if match.Routable != "" {
		x.routable(w, r, false)
		return true
	}
	if match.Slot == "" {
		g.unmatched.Add(1)
		g.logUnmatched(name)
		errorpage.Error(w, r, "404 page not found", http.StatusNotFound)
		return true
	}
	x.slot(w, r, rt.view.Tree().Slots[match.Slot], true)
	return true
}

// authority refuses a request whose TLS name does not stand for the host it
// asks for, and reports whether it may go on.
func (g *sharedGateway) authority(w http.ResponseWriter, r *http.Request, rt *treeRouter, match tree.Match, name string, port uint16) bool {
	if r.TLS == nil {
		return true
	}
	sni, valid := host(r.TLS.ServerName)
	if !valid {
		errorpage.Error(w, r, "unknown TLS authority", 421)
		return false
	}
	if sni != name {
		other := rt.view.Match(sni, port, "/")
		if len(other.Chain) == 0 || other.Chain[0] != match.Chain[0] {
			errorpage.Error(w, r, "misdirected request", http.StatusMisdirectedRequest)
			return false
		}
	}
	return true
}

// slot answers from one slot. intercept is false for the slot an error
// rule handed the request to: it answers as it is (one interception only).
func (x *treeExchange) slot(w http.ResponseWriter, r *http.Request, slot tree.Slot, intercept bool) {
	rt, m := x.rt, x.g.manager
	slowFrom(r.Context()).name(slot.ID, "")
	if record, ok := rt.view.Tree().MaintenanceFor(slot); ok && !rt.pointOff(x.match) {
		x.maintenance(w, r, slot, record)
		return
	}
	now := uint64(time.Now().Unix())
	held := m.slotHeld(slot.ID, "", now)
	if status, off := rt.disabled(x.match, slot, held); off {
		if intercept && x.recover(w, r, slot.ID, "disabled", status, nil) {
			return
		}
		answerStatus(w, r, status)
		return
	}
	switch slot.Kind {
	case tree.SlotStatic:
		serveStatic(w, r, slot, x.override)
		return
	case tree.SlotRedirect:
		serveRedirect(w, r, slot, x.name, x.match.Rest, x.replyStatus)
		return
	}
	binding, route, entry, ok := rt.pick(m, r, slot, x.g.kind, now)
	if !ok {
		// No entry on or with a target: the slot is as if voted off. An
		// entry that is on and names an app whose Spec is not here or is
		// draining is an app between two revisions (a replacement), so
		// the slot answers as held: 503, never 404 (lab 2026-12-06,
		// x8app redeploy answered 404 Not Found).
		status, _ := rt.disabledStatus(x.match, slot, rt.awaitingApp(slot))
		if intercept && x.recover(w, r, slot.ID, "no-target", status, nil) {
			return
		}
		answerStatus(w, r, status)
		return
	}
	if conn, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok && !conn.assign(binding.instance, m.maxConnections(binding.spec)) {
		errorpage.Error(w, r, "ingress connection capacity", 503)
		return
	}
	counter := rt.inflight[slot.ID+"\x00"+entry]
	if counter != nil {
		counter.Add(1)
		defer counter.Add(-1)
	}
	failure := new(string)
	// The mappables above belong to the address asked for, not to the slot an
	// error rule handed the request to.
	var chain []string
	if intercept {
		chain = x.match.Chain
	}
	ctx := context.WithValue(r.Context(), gatewayRequestKey{}, gatewayRequest{Gateway: x.g.kind, Route: route.ID, Tree: &route, Failure: failure, Turned: m.turned(slot.ID, entry, chain)})
	minimal := rt.minimalErrors(x.match)
	var own []FileRule
	if intercept {
		x.chosen = entry
		own = x.ownRules(slot.ID)
	}
	if !intercept || !minimal && !rt.hasErrorRules(x.match, slot.ID, own) {
		binding.instance.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	iw := &interceptWriter{w: w, header: http.Header{}, decide: func(status int, h http.Header) bool {
		return minimal || rt.findRule(x.match, slot.ID, ruleFailure(*failure), status, own) != nil
	}}
	binding.instance.ServeHTTP(iw, r.WithContext(ctx))
	if iw.intercepted && !x.recover(w, r, slot.ID, ruleFailure(*failure), iw.status, iw.header) {
		// No rule took it (or its target is gone): the Seafield page for
		// the status, never the app's body that was held back.
		keepProtocolHeaders(w.Header(), iw.header)
		errorpage.Error(w, r, http.StatusText(iw.status), iw.status)
	}
}

// maintenance answers a slot of an app in maintenance with its page or its
// stand-in, whatever the slot's own on/off and holds say.
func (x *treeExchange) maintenance(w http.ResponseWriter, r *http.Request, slot tree.Slot, record tree.Maintenance) {
	rt, m := x.rt, x.g.manager
	if record.Static != nil {
		slot.Kind, slot.Static = tree.SlotStatic, record.Static
		serveStatic(w, r, slot, x.override)
		return
	}
	stand := tree.Slot{ID: slot.ID, Address: slot.Address, Kind: tree.SlotBalance,
		Entries: []tree.Entry{{ID: tree.EntryID(*record.Target), Target: *record.Target}}}
	// The remembered target of the address stays the app's own.
	stand.Address.Path += "\x00maintenance"
	binding, route, entry, ok := rt.pick(m, r, stand, x.g.kind, uint64(time.Now().Unix()))
	if !ok {
		errorpage.Error(w, r, "maintenance page is not available", http.StatusServiceUnavailable)
		return
	}
	if conn, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok && !conn.assign(binding.instance, m.maxConnections(binding.spec)) {
		errorpage.Error(w, r, "ingress connection capacity", 503)
		return
	}
	ctx := context.WithValue(r.Context(), gatewayRequestKey{}, gatewayRequest{Gateway: x.g.kind, Route: route.ID, Tree: &route, Failure: new(string), Turned: m.turnedStandIn(slot, entry, x.match.Chain)})
	binding.instance.ServeHTTP(w, r.WithContext(ctx))
}

// pointOff reports whether a mappable above the match is turned off.
func (rt *treeRouter) pointOff(m tree.Match) bool {
	for _, id := range m.Chain {
		if n := rt.view.Nodes[id]; n != nil && n.Point != nil && n.Point.Off {
			return true
		}
	}
	return false
}

// turnedStandIn is turned for a request the stand-in of a maintenance record
// answers: taking the app out of maintenance, or naming another stand-in,
// moves it away.
func (m *Manager) turnedStandIn(slot tree.Slot, entry string, chain []string) func() int {
	chain = slices.Clone(chain)
	return func() int {
		rt := m.tree.Load()
		if rt == nil {
			return routeStays
		}
		if rt.pointOff(tree.Match{Chain: chain}) {
			return routeStopped
		}
		s, ok := rt.view.Tree().Slots[slot.ID]
		if !ok {
			return routeStays
		}
		if record, on := rt.view.Tree().MaintenanceFor(s); !on || record.Target == nil || tree.EntryID(*record.Target) != entry {
			return routeMoved
		}
		return routeStays
	}
}

// turnedFileStandIn is turned for a request the target of a file rule
// answers: an address that was off and is on again moves it away.
func (m *Manager) turnedFileStandIn(slot string, chain []string, off bool) func() int {
	chain = slices.Clone(chain)
	return func() int {
		rt := m.tree.Load()
		if rt == nil || !off {
			return routeStays
		}
		s, ok := rt.view.Tree().Slots[slot]
		if !ok {
			return routeStays
		}
		if _, still := rt.disabled(tree.Match{Chain: chain}, s, m.slotHeld(slot, "", uint64(time.Now().Unix()))); !still {
			return routeMoved
		}
		return routeStays
	}
}

// disabled reports whether the path is stopped now and its reply status:
// a hold on the slot (503 by default) or any voted-off point or slot on
// the way (404 by default). Disabled overrides come from the slot, then
// its mappables child to parent.
func (rt *treeRouter) disabled(m tree.Match, slot tree.Slot, held bool) (int, bool) {
	voted := slot.Off
	for _, id := range m.Chain {
		if n := rt.view.Nodes[id]; n != nil && n.Point != nil && n.Point.Off {
			voted = true
		}
	}
	if !held && !voted {
		return 0, false
	}
	return rt.disabledStatus(m, slot, held)
}

func (rt *treeRouter) disabledStatus(m tree.Match, slot tree.Slot, held bool) (int, bool) {
	pick := func(d *tree.Disabled) int {
		if d == nil {
			return 0
		}
		if held {
			return d.Hold
		}
		return d.Voted
	}
	status := pick(slot.Disabled)
	for i := len(m.Chain) - 1; i >= 0 && status == 0; i-- {
		if n := rt.view.Nodes[m.Chain[i]]; n != nil && n.Point != nil {
			status = pick(n.Point.Disabled)
		}
	}
	if status == 0 {
		status = http.StatusNotFound
		if held {
			status = http.StatusServiceUnavailable
		}
	}
	return status, true
}

// treeCandidate is one entry that is on, not held and has a Spec here.
type treeCandidate struct {
	entry   tree.Entry
	binding gatewayBinding
	service string
}

// awaitingApp reports whether slot has an entry that is on and targets an
// app: pick found no Spec for it here, so the app is being replaced or
// has not reached this node yet.
func (rt *treeRouter) awaitingApp(slot tree.Slot) bool {
	if rt.appOf == nil {
		return false
	}
	for _, e := range slot.Entries {
		if _, _, ok := rt.appOf(e.Target); ok && !e.Off {
			return true
		}
	}
	return false
}

// pending says whether the slot is one that is not served yet: every entry on
// names a service of a listener that moves its service list, the service was
// added by a move and has had no healthy backend here yet (or is not in the
// listener yet), and no backend of it is up now. Such a slot answers as if it
// were not there. The state is the listener's node-local record, so it holds
// across a restart; a service of an app's first deploy is never joining.
func (rt *treeRouter) pending(m *Manager, slot tree.Slot, now, clock uint64) bool {
	index := m.treeApps.Load()
	if slot.Kind != tree.SlotBalance || rt.appOf == nil || index == nil {
		return false
	}
	// A slot that is off or held as a whole answers by that status.
	if slot.Off || m.slotHeld(slot.ID, "", now) {
		return false
	}
	if _, on := rt.view.Tree().MaintenanceFor(slot); on {
		return false
	}
	// A path that served before and whose old target is still up keeps going
	// there (keptTarget), whatever is above it.
	if _, ok := rt.keptTarget(m, slot, nil, now, clock); ok {
		return false
	}
	on := false
	for _, e := range slot.Entries {
		if e.Off || m.slotHeld(slot.ID, e.ID, now) {
			continue
		}
		on = true
		tenant, app, ok := rt.appOf(e.Target)
		if !ok {
			return false
		}
		b, ok := (*index)[tenant+"\x00"+app]
		if !ok || !b.spec.ServiceSet {
			return false
		}
		service, known := targetService(b.spec, e.Target)
		if known && (b.instance.serviceUp(service, clock) || !b.instance.joining(service)) {
			return false
		}
		// A listener that is dropping services (a move is under way) and no
		// old target to read: answer 503 here, never from the app above.
		if b.instance.holding() {
			return false
		}
	}
	return on
}

// withoutPending answers a request whose slot is not served yet by matching
// again on the tree without every such slot (nested new paths included),
// until the match is not pending. The slot it ends on must be owned and
// placed here as the first match was; if none is, the first match stays and
// answers 503 as before.
func (g *sharedGateway) withoutPending(rt *treeRouter, match tree.Match, name string, port uint16, path string) tree.Match {
	m := g.manager
	now, clock := uint64(time.Now().Unix()), uint64(time.Now().UnixMilli())
	var hidden []string
	cur := match
	for cur.Slot != "" && rt.pending(m, rt.view.Tree().Slots[cur.Slot], now, clock) {
		hidden = append(hidden, cur.Slot)
		slices.Sort(hidden)
		cur = rt.hidden(hidden).Match(name, port, path)
		if len(hidden) > 16 {
			return match
		}
	}
	if len(hidden) == 0 {
		return match
	}
	if cur.Slot == "" || !treeOwns(cur) || !g.placed(rt, cur) || !rt.slotOpen(m, rt.view.Tree().Slots[cur.Slot], g.kind) {
		return match
	}
	return cur
}

// hidden is the view of the tree without the given slots, built once per set
// for this tree.
func (rt *treeRouter) hidden(slotIDs []string) *tree.View {
	key := strings.Join(slotIDs, "\x00")
	if v, ok := rt.hiddenViews.Load(key); ok {
		return v.(*tree.View)
	}
	t := rt.view.Tree()
	slots := make(map[string]tree.Slot, len(t.Slots))
	for id, s := range t.Slots {
		if !slices.Contains(slotIDs, id) {
			slots[id] = s
		}
	}
	t.Slots = slots
	v, _ := rt.hiddenViews.LoadOrStore(key, tree.Build(t))
	return v.(*tree.View)
}

// pick chooses the slot's entry by its Rotation and names the Spec Service
// it sends to, as the route the instance serves.
func (rt *treeRouter) pick(m *Manager, r *http.Request, slot tree.Slot, gateway string, now uint64) (gatewayBinding, Route, string, bool) {
	index := m.treeApps.Load()
	var all []treeCandidate
	for _, e := range slot.Entries {
		if e.Off || m.slotHeld(slot.ID, e.ID, now) || rt.appOf == nil || index == nil || !gatewayIncludes(rt.entryGateway(m, slot, e), gateway) {
			continue
		}
		tenant, app, ok := rt.appOf(e.Target)
		if !ok {
			continue
		}
		b, ok := (*index)[tenant+"\x00"+app]
		if !ok || b.instance.controlDraining.Load() {
			// A drained app takes no new request, as if it had no Spec here.
			continue
		}
		service, ok := targetService(b.spec, e.Target)
		if !ok {
			continue
		}
		all = append(all, treeCandidate{e, b, service})
	}
	clock := uint64(time.Now().UnixMilli())
	up := all[:0:0]
	for _, x := range all {
		if x.binding.instance.serviceUp(x.service, clock) {
			up = append(up, x)
		}
	}
	if len(up) == 0 {
		if last, ok := rt.keptTarget(m, slot, all, now, clock); ok && gatewayIncludes(rt.entryGateway(m, slot, last.entry), gateway) {
			return last.binding, rt.routeFor(m, slot, last), last.entry.ID, true
		}
	}
	if len(all) == 0 {
		return gatewayBinding{}, Route{}, "", false
	}
	// Entries whose service has a backend up now come first; with none
	// up, all stay and the instance answers backends-empty.
	if len(up) != 0 {
		all = up
	}
	method := "round-robin"
	if slot.Rotation != nil {
		method = slot.Rotation.Method
	}
	var c treeCandidate
	// One candidate takes no turn of the rotation.
	if len(all) == 1 {
		method = "failover"
	}
	switch method {
	case "failover":
		c = all[0]
	case "random":
		c = all[rand.IntN(len(all))]
	case "weighted":
		total := uint64(0)
		for _, x := range all {
			total += uint64(entryWeight(x.entry))
		}
		at := rt.next[slot.ID].Add(1) % total
		for _, x := range all {
			if w := uint64(entryWeight(x.entry)); at < w {
				c = x
				break
			} else {
				at -= w
			}
		}
	case "least-request":
		c = all[0]
		low := int64(-1)
		for _, x := range all {
			if n := rt.inflight[slot.ID+"\x00"+x.entry.ID]; n != nil && (low < 0 || n.Load() < low) {
				c, low = x, n.Load()
			}
		}
	case "hash":
		key := ""
		if slot.Rotation != nil {
			key = hashKey(r, slot.Rotation.Key)
		}
		h := fnv.New64a()
		h.Write([]byte(key))
		c = all[h.Sum64()%uint64(len(all))]
	default:
		c = all[(rt.next[slot.ID].Add(1)-1)%uint64(len(all))]
	}
	if len(up) != 0 && c.binding.spec.ServiceSet {
		if v, ok := m.treeLast.Load(slot.Address.String()); !ok || func() bool {
			l := v.(*treeCandidate)
			return l.binding.instance != c.binding.instance || l.service != c.service || l.entry.ID != c.entry.ID
		}() {
			kept := c
			m.treeLast.Store(slot.Address.String(), &kept)
		}
	}
	return c.binding, rt.routeFor(m, slot, c), c.entry.ID, true
}

// keptTarget is the candidate that served slot last, when the slot now
// names only services of a listener that moves its service list with no
// backend up (the service the path moved to is not here yet or not healthy
// yet) and the one it served is still up: the path goes on there until the
// new service can answer. A slot with nothing on, or one held, never uses it.
func (rt *treeRouter) keptTarget(m *Manager, slot tree.Slot, current []treeCandidate, now, clock uint64) (treeCandidate, bool) {
	v, ok := m.treeLast.Load(slot.Address.String())
	if !ok {
		return treeCandidate{}, false
	}
	last := *v.(*treeCandidate)
	if !last.binding.spec.ServiceSet || last.binding.instance.controlDraining.Load() || !last.binding.instance.serviceUp(last.service, clock) {
		return treeCandidate{}, false
	}
	// Only the instance the app has now: after a down or a replacement the
	// remembered one may be closed.
	if index := m.treeApps.Load(); index == nil || (*index)[last.binding.spec.Tenant+"\x00"+last.binding.spec.App].instance != last.binding.instance {
		return treeCandidate{}, false
	}
	for _, x := range current {
		if x.binding.instance != last.binding.instance || !x.binding.spec.ServiceSet {
			// Another app, or a listener without the mark: not a move of one.
			return treeCandidate{}, false
		}
	}
	waiting := false
	for _, e := range slot.Entries {
		if tenant, app, ok := rt.appOf(e.Target); ok && !e.Off && !m.slotHeld(slot.ID, e.ID, now) && tenant == last.binding.spec.Tenant && app == last.binding.spec.App {
			waiting = true
		}
	}
	return last, waiting
}

func (rt *treeRouter) routeFor(m *Manager, slot tree.Slot, c treeCandidate) Route {
	route := Route{ID: "tree/" + slot.ID + "/" + c.entry.ID, Host: slot.Address.Host, Prefix: "/", Service: c.service, Gateway: rt.entryGateway(m, slot, c.entry)}
	if len(c.entry.Target.Balance) != 0 {
		var b Balance
		if json.Unmarshal(c.entry.Target.Balance, &b) == nil && b.Validate() == nil {
			route.Balance = &b
		}
	}
	tenant, app, _ := rt.appOf(c.entry.Target)
	route.Limits = m.slotLimits(slot, AppSlot{tenant, app, slot.ID}, c.binding.spec)
	return route
}

// AppSlot names an app's tree slot.
type AppSlot struct{ Tenant, App, Slot string }

// SetAppLimits installs the route limits of the apps' own ingress lines,
// used for a slot that has none of its own.
func (m *Manager) SetAppLimits(limits map[AppSlot]RouteLimits) { m.appLimits.Store(&limits) }

// slotLimits are the limits of one request on slot: the slot's own, else
// those of the app's ingress line. A line's `requests` applies when the file
// wrote it, within the instance's bound; otherwise the bound holds.
func (m *Manager) slotLimits(slot tree.Slot, key AppSlot, spec Spec) *RouteLimits {
	var l RouteLimits
	maxRequests := spec.MaxRequests
	if len(slot.Limits) != 0 {
		if json.Unmarshal(slot.Limits, &l) != nil {
			return nil
		}
	} else {
		declared := m.appLimits.Load()
		if declared == nil {
			return nil
		}
		found := false
		if l, found = (*declared)[key]; !found {
			return nil
		}
		maxRequests = m.maxRequests(spec)
		if l.RequestsWritten {
			l.Requests = min(l.Requests, maxRequests)
		} else {
			l.Requests = maxRequests
		}
	}
	if l.Validate(maxRequests) != nil {
		return nil
	}
	return &l
}

func entryWeight(e tree.Entry) uint32 {
	if e.Weight == 0 {
		return 1
	}
	return e.Weight
}

// hashKey reads the hash rotation key: source-ip, header:<name> or
// cookie:<name>.
func hashKey(r *http.Request, key string) string {
	switch {
	case key == "source-ip":
		h, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return r.RemoteAddr
		}
		return h
	case strings.HasPrefix(key, "header:"):
		return r.Header.Get(strings.TrimPrefix(key, "header:"))
	case strings.HasPrefix(key, "cookie:"):
		if c, err := r.Cookie(strings.TrimPrefix(key, "cookie:")); err == nil {
			return c.Value
		}
	}
	return ""
}

// treeRoutes are the tree's routes to the Spec s: one per slot entry whose
// target resolves to it, as pick names them. Blocks and certificate
// observations read them.
func (m *Manager) treeRoutes(s Spec) []Route {
	rt := m.tree.Load()
	if rt == nil || rt.appOf == nil {
		return nil
	}
	ids := make([]string, 0, len(rt.view.Tree().Slots))
	for id := range rt.view.Tree().Slots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []Route
	for _, id := range ids {
		slot := rt.view.Tree().Slots[id]
		for _, e := range slot.Entries {
			tenant, app, ok := rt.appOf(e.Target)
			if !ok || tenant != s.Tenant || app != s.App {
				continue
			}
			if service, ok := targetService(s, e.Target); ok {
				out = append(out, Route{ID: "tree/" + slot.ID + "/" + e.ID, Host: slot.Address.Host, Prefix: "/", Service: service, Gateway: rt.entryGateway(m, slot, e)})
			}
		}
	}
	return out
}

// targetService finds the Spec Service of a target: the one resolved from
// its service and port, or the Spec's only Service when the target names
// none (a standalone container, a cluster app, a registry).
func targetService(s Spec, t tree.Target) (string, bool) {
	for _, svc := range s.Services {
		if svc.Source == nil {
			continue
		}
		if (t.Service == "" || svc.Source.Service == t.Service) && (t.Port == 0 || svc.Source.Port == t.Port) {
			return svc.ID, true
		}
	}
	if t.Service == "" && len(s.Services) == 1 {
		return s.Services[0].ID, true
	}
	// A Service with no Source (a cluster-level Spec) is named by its ID.
	for _, svc := range s.Services {
		if svc.Source == nil && t.Service != "" && svc.ID == t.Service {
			return svc.ID, true
		}
	}
	return "", false
}

// refreshTreeAppsLocked rebuilds the (tenant, app) index of live Specs.
// Called with m.mu.
func (m *Manager) refreshTreeAppsLocked() {
	index := map[string]gatewayBinding{}
	keys := make([]string, 0, len(m.instances))
	for key := range m.instances {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		i := m.instances[key]
		i.mu.Lock()
		s, gone := i.record.Spec, i.record.Gone
		i.mu.Unlock()
		k := s.Tenant + "\x00" + s.App
		if gone || s.Lifecycle.Drain || s.App == "" {
			continue
		}
		if _, dup := index[k]; dup {
			continue
		}
		index[k] = gatewayBinding{instance: i, spec: s}
	}
	m.treeApps.Store(&index)
}

func serveStatic(w http.ResponseWriter, r *http.Request, slot tree.Slot, override int) {
	s := slot.Static
	if limit := staticBodyLimit(slot); limit > 0 && r.ContentLength > limit {
		errorpage.Error(w, r, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	for k, v := range s.Headers {
		w.Header().Set(k, v)
	}
	if s.ContentType != "" {
		w.Header().Set("Content-Type", s.ContentType)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(s.Body)))
	status := s.Status
	if override != 0 {
		status = override
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(s.Body)
	}
}

func staticBodyLimit(slot tree.Slot) int64 {
	if len(slot.Limits) == 0 {
		return 0
	}
	var l RouteLimits
	if json.Unmarshal(slot.Limits, &l) != nil {
		return 0
	}
	return l.BodyBytes
}

// serveRedirect answers with the slot's address: {host}, {path} and
// {rest} are filled in, and for a slot an error rule reached also
// {status} (the failed status) and {url} (the request's address, escaped);
// KeepQuery carries the query.
func serveRedirect(w http.ResponseWriter, r *http.Request, slot tree.Slot, name, rest string, failed int) {
	d := slot.Redirect
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	failedText := ""
	if failed != 0 {
		failedText = strconv.Itoa(failed)
	}
	to := strings.NewReplacer("{host}", name, "{path}", strings.TrimPrefix(r.URL.Path, "/"), "{rest}", strings.TrimPrefix(rest, "/"), "{status}", failedText, "{url}", url.QueryEscape(scheme+"://"+r.Host+r.URL.RequestURI())).Replace(d.To)
	if d.KeepQuery && r.URL.RawQuery != "" {
		sep := "?"
		if strings.Contains(to, "?") {
			sep = "&"
		}
		to += sep + r.URL.RawQuery
	}
	status := d.Status
	if status == 0 {
		status = http.StatusFound
	}
	http.Redirect(w, r, to, status)
}

// SlotState is a tree slot that does not take traffic on this node now,
// and why: off (voted off on the slot or a mappable above it), held (a
// hold here; Reason is the hold's) or no-target (no entry is on with a
// Spec on this node). A slot that is not listed is on.
type SlotState struct {
	Slot   string
	State  string
	Reason string `json:",omitempty"`
	// Cause is the mappable above that is voted off, when the slot itself
	// is not (off inherited from a parent).
	Cause string `json:",omitempty"`
}

// TreeSlotStates lists the installed tree's slots that are not on here.
func (m *Manager) TreeSlotStates() []SlotState {
	rt := m.tree.Load()
	if rt == nil {
		return nil
	}
	now := uint64(time.Now().Unix())
	holds := m.slotHolds.Load()
	index := m.treeApps.Load()
	var out []SlotState
	for id, slot := range rt.view.Tree().Slots {
		voted, cause := slot.Off, ""
		for n := rt.view.Nodes[rt.view.SlotParent[id]]; n != nil && !voted; n = rt.view.Nodes[n.Parent] {
			if n.Point != nil && n.Point.Off {
				voted, cause = true, n.ID
			}
			if n.Parent == "" || n.Parent == n.ID {
				break
			}
		}
		switch {
		case voted:
			out = append(out, SlotState{Slot: id, State: "off", Cause: cause})
		case m.slotHeld(id, "", now):
			out = append(out, SlotState{Slot: id, State: "held", Reason: (*holds)[slotHoldKey(id, "")].Reason})
		case slot.Kind == tree.SlotBalance && !rt.hasTarget(m, slot, index, now):
			out = append(out, SlotState{Slot: id, State: "no-target"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

func (rt *treeRouter) hasTarget(m *Manager, slot tree.Slot, index *map[string]gatewayBinding, now uint64) bool {
	if index == nil || rt.appOf == nil {
		return false
	}
	for _, e := range slot.Entries {
		if e.Off || m.slotHeld(slot.ID, e.ID, now) {
			continue
		}
		tenant, app, ok := rt.appOf(e.Target)
		if !ok {
			continue
		}
		if b, ok := (*index)[tenant+"\x00"+app]; ok && !b.instance.controlDraining.Load() {
			if _, ok := targetService(b.spec, e.Target); ok {
				return true
			}
		}
	}
	return false
}

// serviceUp reports whether the instance's service has a backend that can
// take a request now (the same judgment as Observe's Ready): the tree
// rotates entries, and an entry whose service has none would answer
// backends-empty while another entry could serve.
func (i *instance) serviceUp(service string, now uint64) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.serviceUpLocked(service, now)
}

func (i *instance) serviceUpLocked(service string, now uint64) bool {
	j, ok := i.record.Balances[service]
	if !ok {
		return false
	}
	for _, b := range j.Backends {
		declared, exists := backendByID(i.record.Spec, b.Spec.ID, b.Spec.Generation)
		if exists && !declared.Suspended && b.Spec.Healthy && !b.Spec.Draining {
			return true
		}
	}
	return false
}

// What the tree has done since to the route that was chosen for a request.
const (
	routeStays = iota
	// routeMoved: the entry is off and another of the slot takes over.
	routeMoved
	// routeStopped: the address no longer serves its app.
	routeStopped
)

// turned reports, against the tree as it is when asked, what has become of the
// slot, the entry and the mappables on the way.
func (m *Manager) turned(slot, entry string, chain []string) func() int {
	chain = slices.Clone(chain)
	return func() int {
		rt := m.tree.Load()
		if rt == nil {
			return routeStays
		}
		for _, id := range chain {
			if n := rt.view.Nodes[id]; n != nil && n.Point != nil && n.Point.Off {
				return routeStopped
			}
		}
		s, ok := rt.view.Tree().Slots[slot]
		if !ok {
			return routeStays
		}
		if _, on := rt.view.Tree().MaintenanceFor(s); on {
			return routeStopped
		}
		off, other := false, false
		for _, e := range s.Entries {
			if e.ID == entry {
				off = e.Off
			} else if !e.Off {
				other = true
			}
		}
		switch {
		case s.Off || off && !other:
			return routeStopped
		case off:
			return routeMoved
		}
		return routeStays
	}
}
