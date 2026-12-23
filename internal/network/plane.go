// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/netip"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type PacketPeer struct {
	// WireKey is the current authenticated key for this original resource owner.
	// Zero preserves the original unrotated owner/session contract.
	WireKey [32]byte
	Session *sfcp.Session
	Path    sfcp.PathPair
	// Via are this peer's other sessions, through relays, that may carry its
	// packets (IPv4 only): a packet is taken on any of them with a current
	// path, whichever session this node sends on, because each end chooses its
	// own relay. Sending uses Session unless a path choice names one of these.
	Via []PacketPath
	// Across are this peer's paths across an open virtual bridge, by the
	// ID of the network it is a member of there. A server that is a member
	// of two networks bridged to this one has one path for each: a frame
	// to or from an endpoint of one of them needs that network's path, so
	// a path never carries another network's packets (virtual-bridge.md 6).
	// Empty: Path carries every network, as before.
	Across map[[16]byte]sfcp.PathPair
}

// PacketPath is one session and its sampled path. Network is the network the
// path was sampled for; zero means it carries every network of the peer, as a
// direct Path does without Across.
type PacketPath struct {
	Session *sfcp.Session
	Path    sfcp.PathPair
	Network [16]byte
}

type PacketPlan struct {
	// WireKey changes transport authentication, never endpoint ownership.
	WireKey [32]byte
	// LocalOwners contains only original owners resolved to this current node
	// by the same committed view, for the existing local route relay.
	LocalOwners map[[32]byte]bool
	Policy      PacketPolicy
	Peers       map[[32]byte]PacketPeer
	Gate        PacketGate
	// Admit runs on the plane's one bounded local-admission worker. The TUN
	// reader and receive/write paths keep serving already admitted traffic.
	Admit func(context.Context, []byte) error
	Relay func(Endpoint, [16]byte, []byte) error
	// Virtual holds the virtual owners (VPN apps) whose users' addresses are
	// endpoints of Policy. An entry's key is never a peer, a wire key or this
	// node: such an entry is left out when the plan is published.
	Virtual map[[32]byte]VirtualPlan
}

// PacketGate only reads an already published, durably coordinated flow view.
// It must not perform control/native IO or wait for an owner's effect lock:
// Receive runs inside the bounded SFCP packet handler. New-flow coordination
// belongs to the surrounding route owner, before these bytes can be forwarded.
type PacketGate interface {
	Allows(sender [32]byte, packet []byte) bool
}

// Route kind2 carries Token in its existing 16-byte tag3. Endpoint is derived
// from the same original flow and current Book, then checked against Policy.
type PacketBinding struct {
	Token    [16]byte
	Endpoint Endpoint
}
type PacketBindingGate interface {
	PacketBinding(sender [32]byte, packet []byte) (PacketBinding, bool)
}
type PacketLimits struct{ QueuePackets, QueueBytes int }

// PacketPlane borrows one TUN FD. Stop joins IO and the local admission worker;
// only the surrounding journal owner may return its pin or close the FD.
type PacketPlane struct {
	// replies bounds the ICMP answers for packets a relay path refuses.
	replies   replyLimiter
	local     [32]byte
	network   [16]byte
	spec      TunnelSpec
	io        PacketIO
	plan      atomic.Pointer[PacketPlan]
	routes    atomic.Pointer[[]netip.Prefix]
	ctx       context.Context
	cancel    context.CancelFunc
	stop      sync.Once
	wg        sync.WaitGroup
	queue     chan queuedPacket
	admission chan routeAdmissionCandidate
	admitting atomic.Bool
	limit     int64
	bytes     atomic.Int64
	mu        sync.Mutex
	receiving sync.RWMutex
	flowIO    sync.RWMutex
	err       error
	// users is live: the candidate each user address last came through.
	users virtualMemory
	// dropLogged is when a dropped packet was last logged (plane_drops.go).
	dropLogged atomic.Int64
}

// Plans are copied on publication. A committed source change atomically
// replaces endpoint authority; queued incoming bytes are validated again.
func (p *PacketPlane) SetPlan(plan PacketPlan) {
	copy := PacketPlan{WireKey: plan.WireKey, LocalOwners: make(map[[32]byte]bool, len(plan.LocalOwners)), Policy: plan.Policy, Peers: make(map[[32]byte]PacketPeer, len(plan.Peers)), Gate: plan.Gate, Admit: plan.Admit, Relay: plan.Relay}
	for key, peer := range plan.Peers {
		peer.Across = maps.Clone(peer.Across)
		copy.Peers[key] = peer
	}
	for key, local := range plan.LocalOwners {
		copy.LocalOwners[key] = local
	}
	for owner, v := range plan.Virtual {
		if _, peer := plan.Peers[owner]; peer || owner == p.local || owner == plan.WireKey || owner == ([32]byte{}) {
			continue
		}
		if _, member := v.Candidates[owner]; member {
			continue
		}
		cands := make(map[[32]byte]PacketPeer, len(v.Candidates))
		for key, peer := range v.Candidates {
			if key == p.local || key == ([32]byte{}) {
				continue
			}
			peer.Across = maps.Clone(peer.Across)
			cands[key] = peer
		}
		v.Candidates = cands
		if copy.Virtual == nil {
			copy.Virtual = map[[32]byte]VirtualPlan{}
		}
		copy.Virtual[owner] = v
	}
	p.plan.Store(&copy)
	p.users.prune(p.local, &copy)
	if _, bound := plan.Gate.(PacketBindingGate); p.spec.RoutePolicy != nil && (plan.Gate == nil || !bound) {
		p.fail(ErrPolicy)
	}
}

// Retargetable: a plane without a route policy that is still serving.
func (p *PacketPlane) Retargetable() bool { return p.spec.RoutePolicy == nil && p.Err() == nil }

// Retarget follows a member joining or leaving a TUN network without stopping
// the plane: the new route set and peer plan replace the old ones atomically
// while the same TUN FD keeps serving. Anything else in the spec, or a route
// policy, still needs a new plane.
func (p *PacketPlane) Retarget(spec TunnelSpec, plan PacketPlan) error {
	if p.spec.RoutePolicy != nil || spec.RoutePolicy != nil || p.Err() != nil {
		return ErrPolicy
	}
	a, b := p.spec.Clone(), spec.Clone()
	a.Routes, b.Routes = nil, nil
	a.HostRoutes, b.HostRoutes = nil, nil
	a.HostSources, b.HostSources = nil, nil
	a.BridgeRoutes, b.BridgeRoutes = nil, nil
	a.Lifecycle, b.Lifecycle = schema.Lifecycle{}, schema.Lifecycle{}
	if !reflect.DeepEqual(a, b) {
		return ErrPolicy
	}
	routes := spec.Overlay()
	p.SetPlan(plan)
	p.routes.Store(&routes)
	return nil
}

func NewPacketPlane(ctx context.Context, local [32]byte, network [16]byte, spec TunnelSpec, io PacketIO, limits PacketLimits, plan PacketPlan) (*PacketPlane, error) {
	if ctx.Err() != nil || local == [32]byte{} || network == [16]byte{} || io == nil || spec.MTU < 1280 || spec.MTU > 65535 || limits.QueuePackets < 1 || limits.QueuePackets > 65536 || limits.QueueBytes < spec.MTU || limits.QueueBytes > 64<<20 {
		return nil, ErrPolicy
	}
	if spec.RoutePolicy != nil && (!spec.RoutePolicy.valid(spec) || plan.Gate == nil) {
		return nil, ErrPolicy
	}
	if _, bound := plan.Gate.(PacketBindingGate); spec.RoutePolicy != nil && !bound {
		return nil, ErrPolicy
	}
	if err := io.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	if err := io.SetWriteDeadline(time.Time{}); err != nil {
		return nil, err
	}
	c, cancel := context.WithCancel(ctx)
	spec = spec.Clone()
	p := &PacketPlane{local: local, network: network, spec: spec, io: io, ctx: c, cancel: cancel, queue: make(chan queuedPacket, limits.QueuePackets), limit: int64(limits.QueueBytes)}
	if spec.RoutePolicy != nil {
		p.admission = make(chan routeAdmissionCandidate, 1)
	}
	routes := spec.Overlay()
	p.routes.Store(&routes)
	p.SetPlan(plan)
	p.wg.Add(3)
	go func() {
		defer p.wg.Done()
		<-c.Done()
		_ = io.SetReadDeadline(time.Now())
		_ = io.SetWriteDeadline(time.Now())
	}()
	go func() { defer p.wg.Done(); p.read() }()
	go func() { defer p.wg.Done(); p.write() }()
	if spec.RoutePolicy != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.admit() }()
	}
	return p, nil
}
func (p *PacketPlane) fail(err error) {
	if p.ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	p.err = errors.Join(p.err, err)
	p.mu.Unlock()
	p.cancel()
}
func (p *PacketPlane) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// PathReady observes the actual running IO plan, never flow admission, native
// authorization, quorum, service health or successful packet transmission.
func (p *PacketPlane) PathReady() bool {
	if p == nil || p.ctx == nil || p.ctx.Err() != nil {
		return false
	}
	plan := p.plan.Load()
	if plan == nil {
		return false
	}
	if len(plan.Peers) == 0 {
		return p.spec.RoutePolicy != nil && plan.Relay != nil
	}
	for _, peer := range plan.Peers {
		if len(peer.Across) == 0 && !p.carries(peer, nil, p.network) {
			return false
		}
		for network := range peer.Across {
			if !p.carries(peer, nil, network) {
				return false
			}
		}
	}
	return true
}
func (p *PacketPlane) Stop() error {
	p.stop.Do(func() {
		p.cancel()
		// A local relay can enter another plane's receive path. Do not hold
		// the receive lock while joining workers; two stopping peers could
		// otherwise wait on one another. Cancellation rejects new receives.
		p.wg.Wait()
		p.receiving.Lock()
		defer p.receiving.Unlock()
		for {
			select {
			case b := <-p.queue:
				p.bytes.Add(-b.size)
			case candidate := <-p.admission:
				p.releaseAdmission(candidate)
			default:
				return
			}
		}
	})
	return p.Err()
}
func (p *PacketPlane) routed(address []byte) bool {
	_, dst, err := PacketAddresses(address)
	if err != nil {
		return false
	}
	for _, route := range *p.routes.Load() {
		if route.Contains(dst) {
			return true
		}
	}
	return false
}

func (p *PacketPlane) permitted(plan *PacketPlan, sender [32]byte, localPacket bool, packet []byte) bool {
	if p.spec.RoutePolicy != nil && (!p.spec.RoutePolicy.allows(localPacket, packet) || plan.Gate == nil) {
		return false
	}
	return plan.Gate == nil || plan.Gate.Allows(sender, packet)
}

// Accepts is a read-only dispatch predicate. Receive and final native write
// recheck the same current plan, gate and authenticated Session afterwards.
func (p *PacketPlane) Accepts(s *sfcp.Session, f sfcp.Frame) bool {
	return p != nil && p.ctx != nil && p.ctx.Err() == nil && p.admitted(s, f)
}

func (p *PacketPlane) outboundTarget(plan *PacketPlan, packet []byte) (Endpoint, bool, error) {
	target, err := plan.Policy.Outbound(p.local, p.network, p.spec.MTU, packet)
	local := false
	if p.spec.RoutePolicy != nil && plan.Relay != nil {
		if err != nil {
			target, err = plan.Policy.LocalRoute(p.local, p.network, p.spec.MTU, packet)
			local = err == nil
		} else {
			local = plan.LocalOwners[target.Owner]
		}
	}
	return target, local, err
}

func (p *PacketPlane) read() {
	b := make([]byte, 65536)
	for p.ctx.Err() == nil {
		n, err := p.io.Read(b)
		if err != nil {
			p.fail(err)
			return
		}
		if n == 0 {
			p.fail(io.ErrNoProgress)
			return
		}
		plan := p.plan.Load()
		target, local, err := p.outboundTarget(plan, b[:n])
		if !p.routed(b[:n]) {
			continue
		}
		if err != nil {
			p.noteOutboundDrop(plan, b[:n], "no endpoint")
			continue
		}
		if _, virtual := plan.Virtual[target.Owner]; virtual && !local {
			// A user of a VPN app: the route (a candidate here or a peer)
			// is chosen when the packet is sent, from the same plan.
			if _, deliver, why := p.virtualRoute(plan, target.Owner, packetDst(b[:n]), target.Network); deliver == nil && why != "" {
				p.noteOutboundDrop(plan, b[:n], why)
				continue
			}
		} else {
			peer, known := plan.Peers[target.Owner]
			if !local && !known {
				p.noteOutboundDrop(plan, b[:n], "no peer for destination owner "+short(target.Owner[:]))
				continue
			}
			if !local && !p.carries(peer, nil, target.Network) {
				p.noteOutboundDrop(plan, b[:n], "the path to the destination's server is not current")
				continue
			}
		}
		identity, allowed := p.outboundIdentity(plan, target, b[:n])
		if !allowed {
			p.offerAdmission(plan, target, local, b[:n])
			continue
		}
		p.forwardPacket(target, local, identity, b[:n])
	}
}

// One candidate is either waiting or executing for this plane. Additional
// unadmitted packets are dropped, never queued into another native operation.
// Its bytes belong to this worker, not the reader's next TUN buffer.
type routeAdmissionCandidate struct {
	plan   *PacketPlan
	target Endpoint
	local  bool
	packet []byte
}

func (p *PacketPlane) reserveBytes(size int64) bool {
	for {
		used := p.bytes.Load()
		if size > p.limit-used {
			return false
		}
		if p.bytes.CompareAndSwap(used, used+size) {
			return true
		}
	}
}

func (p *PacketPlane) offerAdmission(plan *PacketPlan, target Endpoint, local bool, packet []byte) {
	if p.admission == nil || !p.spec.RoutePolicy.allows(true, packet) || plan.Admit == nil || !p.admitting.CompareAndSwap(false, true) {
		return
	}
	if !p.reserveBytes(int64(len(packet))) {
		p.admitting.Store(false)
		return
	}
	candidate := routeAdmissionCandidate{plan: plan, target: target, local: local, packet: bytes.Clone(packet)}
	select {
	case <-p.ctx.Done():
		p.releaseAdmission(candidate)
	case p.admission <- candidate:
	default:
		p.releaseAdmission(candidate)
	}
}

func (p *PacketPlane) releaseAdmission(candidate routeAdmissionCandidate) {
	p.bytes.Add(-int64(len(candidate.packet)))
	p.admitting.Store(false)
}

func (p *PacketPlane) admit() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case candidate := <-p.admission:
			p.runAdmission(candidate)
			p.releaseAdmission(candidate)
		}
	}
}

func (p *PacketPlane) runAdmission(candidate routeAdmissionCandidate) {
	if p.ctx.Err() != nil || candidate.plan.Admit(p.ctx, candidate.packet) != nil {
		return
	}
	// Native/quorum IO can cross policy or path changes. Use the current
	// gate and original target; final IO checks the captured token again.
	plan := p.plan.Load()
	current, local, err := p.outboundTarget(plan, candidate.packet)
	if local != candidate.local {
		return
	}
	identity, allowed := p.outboundIdentity(plan, candidate.target, candidate.packet)
	if err != nil || current != candidate.target || !allowed {
		return
	}
	p.forwardPacket(candidate.target, candidate.local, identity, candidate.packet)
}

// Capture permission and its incarnation from ONE gate view. A final send
// cannot exchange an already admitted packet's old token for a new lifetime.
func (p *PacketPlane) outboundIdentity(plan *PacketPlan, target Endpoint, packet []byte) ([16]byte, bool) {
	if p.spec.RoutePolicy == nil {
		return target.ID, p.permitted(plan, p.local, true, packet)
	}
	if !p.spec.RoutePolicy.allows(true, packet) {
		return [16]byte{}, false
	}
	gate, bound := plan.Gate.(PacketBindingGate)
	if !bound {
		return [16]byte{}, false
	}
	binding, valid := gate.PacketBinding(p.local, packet)
	return binding.Token, valid && binding.Token != ([16]byte{}) && binding.Endpoint == target
}

// Admission/control IO happens before this lock. A Closing gate publication
// followed by PacketBarrier joins all previously admitted final IO without
// stopping this plane or the policy's unrelated flows.
func (p *PacketPlane) forwardPacket(target Endpoint, local bool, original [16]byte, packet []byte) {
	reply, answer := p.forwardLocked(target, local, original, packet)
	p.sendReply(reply)
	p.answerSender(answer)
}

// forwardLocked is forwardPacket under the plane's lock; what a virtual
// owner's delivery asks to send back is returned, to be sent without it.
func (p *PacketPlane) forwardLocked(target Endpoint, local bool, original [16]byte, packet []byte) (reply, answer []byte) {
	p.flowIO.RLock()
	defer p.flowIO.RUnlock()
	plan := p.plan.Load()
	identity, allowed := p.outboundIdentity(plan, target, packet)
	if p.ctx.Err() != nil || !allowed || identity != original {
		return nil, nil
	}
	current, currentLocal, err := p.outboundTarget(plan, packet)
	if currentLocal != local {
		return nil, nil
	}
	if err != nil || current != target {
		return nil, nil
	}
	// The frame names the receiver's plane: across an open virtual bridge
	// the destination's network, unless the receiver is in this one too.
	if local {
		_ = plan.Relay(target, identity, packet)
		return nil, nil
	}
	var peer PacketPeer
	if _, virtual := plan.Virtual[target.Owner]; virtual {
		var deliver func([]byte) []byte
		var why string
		if peer, deliver, why = p.virtualRoute(plan, target.Owner, packetDst(packet), target.Network); why != "" {
			return nil, nil
		} else if deliver != nil {
			return deliver(packet), nil
		}
	} else {
		var known bool
		if peer, known = plan.Peers[target.Owner]; !known || !p.carries(peer, nil, target.Network) {
			return nil, nil
		}
	}
	// The packet is permitted and the path is current: only now may a packet
	// that does not fit a relay path be answered (never one the policy
	// denied), for an ordinary peer and for the anchor of a VPN user alike.
	if why := p.relayFits(peer, target.Network, packet); why != "" {
		p.noteOutboundDrop(plan, packet, why)
		return nil, p.answerFor(peer, target.Network, packet)
	}
	_ = p.sendFrame(plan, peer, target, identity, packet)
	return nil, nil
}

// PacketBarrier requires the caller to have durably closed the original flow
// and published its denying gate. Old queued bytes are harmless only because
// every final write checks that gate again under this same lock.
func (p *PacketPlane) PacketBarrier(ctx context.Context) error {
	if p.spec.RoutePolicy == nil {
		return ErrPolicy
	}
	timer := time.NewTicker(2 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.flowIO.TryLock() {
			p.flowIO.Unlock()
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type queuedPacket struct {
	session *sfcp.Session
	frame   sfcp.Frame
	size    int64
	local   bool
}

func (p *PacketPlane) admitted(s *sfcp.Session, f sfcp.Frame) bool {
	if s == nil || f.Purpose != sfcp.Packet || len(f.Fields) < 4 || len(f.Fields[0].Value) != 32 || len(f.Fields[1].Value) != 16 || len(f.Fields[2].Value) != 16 {
		return false
	}
	plan := p.plan.Load()
	if plan == nil {
		return false
	}
	wire := [32]byte(s.Peer().Key)
	src, _, err := PacketAddresses(f.Fields[3].Value)
	source, exists := plan.Policy.byAddress[src]
	if err != nil || !exists || !plan.Policy.reaches(p.network, source.Network) {
		return false
	}
	if s.Via() != "" && !src.Unmap().Is4() {
		// Relay paths carry IPv4 only: IPv6 over relays is postponed past
		// 0.2.0.
		return false
	}
	owner := source.Owner
	peer, known := plan.Peers[owner]
	expectedWire := peer.WireKey
	if expectedWire == ([32]byte{}) {
		expectedWire = owner
	}
	if _, virtual := plan.Virtual[owner]; virtual {
		// A user's packet comes from a committed candidate of the app,
		// whichever one this node thinks is current: the session's own key
		// must be one of them.
		peer, known = plan.Virtual[owner].Candidates[wire]
		expectedWire = wire
	}
	endpoint, valid := p.packetEndpoint(plan, owner, f)
	return valid && known && expectedWire == wire && p.carries(peer, s, source.Network) && [32]byte(f.Fields[0].Value) == wire && [16]byte(f.Fields[1].Value) == p.network && plan.Policy.InboundTo(p.local, owner, p.network, endpoint, p.spec.MTU, f.Fields[3].Value, plan.serves) == nil && p.permitted(plan, owner, false, f.Fields[3].Value)
}

// carries reports whether peer's session may carry this network's packets
// for its owner: a session with a current path whose MTU fits the network.
// received is the session a packet arrived on (nil when sending); it must be
// that same session. other is the network of the peer's endpoint (the
// destination when sending, the source when receiving): across an open
// virtual bridge only that network's path carries it (PacketPeer.Across).
// This is the single place a transit session (0.1.1,
// devel/design/sfcp-transit.md) will be admitted.
func (p *PacketPlane) carries(peer PacketPeer, received *sfcp.Session, other [16]byte) bool {
	if peer.Session == nil || received != nil && peer.Session != received {
		// A packet arriving through a relay is taken on any of the peer's via
		// sessions with a current path: no network-specific MTU (it is limited
		// by the path's own limit when sending) and no bridge paths (a relay
		// path carries only the network it was sampled for).
		if received != nil && received.Via() != "" {
			// Like Path and Across: with Across, a packet of a network needs
			// the via path sampled for that network; without, one path
			// carries every network.
			for _, v := range peer.Via {
				if v.Session != received || !v.Session.PathCurrent(v.Path) {
					continue
				}
				if len(peer.Across) == 0 && v.Network == ([16]byte{}) || v.Network == other {
					return true
				}
			}
		}
		return false
	}
	path, ok := p.pathFor(peer, other)
	if !ok {
		return false
	}
	// A path through a relay is sampled at its own, smaller limit: a packet
	// that does not fit it is refused and answered when it is sent
	// (relayFits), not by the network's MTU here.
	if peer.Session.Via() != "" {
		return peer.Session.PathCurrent(path)
	}
	return path.MTU() >= p.spec.MTU && peer.Session.PathCurrent(path)
}

// pathFor is the path of peer's session that carries a packet of network
// other: its own Path, or with bridge paths (Across) the one sampled for that
// network. carries and relayFits both ask it, so they never disagree.
func (p *PacketPlane) pathFor(peer PacketPeer, other [16]byte) (sfcp.PathPair, bool) {
	if len(peer.Across) > 0 && other != p.network {
		across, found := peer.Across[other]
		return across, found
	}
	return peer.Path, true
}

func (p *PacketPlane) packetEndpoint(plan *PacketPlan, sender [32]byte, f sfcp.Frame) ([16]byte, bool) {
	if p.spec.RoutePolicy == nil {
		return [16]byte(f.Fields[2].Value), f.Kind == 1
	}
	gate, bound := plan.Gate.(PacketBindingGate)
	if !bound || f.Kind != 2 {
		return [16]byte{}, false
	}
	binding, valid := gate.PacketBinding(sender, f.Fields[3].Value)
	if !valid || binding.Token == ([16]byte{}) || binding.Token != [16]byte(f.Fields[2].Value) || binding.Endpoint.Owner != p.local || binding.Endpoint.Network != p.network {
		return [16]byte{}, false
	}
	return binding.Endpoint.ID, true
}

// Receive never blocks a QUIC handler. Queue count and payload bytes have
// separate limits. The encoded frame retains the ordinary endpoint or bilateral
// route flow incarnation for revalidation after a committed plan replacement.
func (p *PacketPlane) Receive(s *sfcp.Session, f sfcp.Frame) error {
	return p.receive(s, f, false)
}

// ReceiveLocal is used solely by the other original route plane on this node.
// The same bounded queue and current endpoint/policy/flow gate apply. It cannot
// turn an authenticated remote packet into local provenance.
func (p *PacketPlane) ReceiveLocal(token [16]byte, packet []byte) error {
	if p.spec.RoutePolicy == nil {
		return sfcp.ErrAdmission
	}
	plan := p.plan.Load()
	src, _, err := PacketAddresses(packet)
	source, exists := plan.Policy.byAddress[src]
	if err != nil || !exists || source.Network != p.network || source.Owner != p.local && !plan.LocalOwners[source.Owner] {
		return sfcp.ErrAdmission
	}
	owner := source.Owner
	f := sfcp.Frame{Purpose: sfcp.Packet, Kind: 2, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: owner[:]}, {Tag: 2, Required: true, Value: p.network[:]}, {Tag: 3, Required: true, Value: token[:]}, {Tag: 4, Required: true, Value: packet}}}
	return p.receive(nil, f, true)
}

func (p *PacketPlane) admittedLocal(f sfcp.Frame) bool {
	if p.spec.RoutePolicy == nil || f.Purpose != sfcp.Packet || f.Kind != 2 || len(f.Fields) < 4 || len(f.Fields[0].Value) != 32 || len(f.Fields[1].Value) != 16 || len(f.Fields[2].Value) != 16 || [16]byte(f.Fields[1].Value) != p.network {
		return false
	}
	plan := p.plan.Load()
	owner := [32]byte(f.Fields[0].Value)
	if owner != p.local && !plan.LocalOwners[owner] {
		return false
	}
	endpoint, valid := p.packetEndpoint(plan, owner, f)
	var err error
	if owner == p.local {
		err = plan.Policy.LocalInbound(p.local, p.network, endpoint, p.spec.MTU, f.Fields[3].Value)
	} else {
		err = plan.Policy.Inbound(p.local, owner, p.network, endpoint, p.spec.MTU, f.Fields[3].Value)
	}
	return valid && err == nil && p.permitted(plan, owner, false, f.Fields[3].Value)
}

func (p *PacketPlane) receive(s *sfcp.Session, f sfcp.Frame, local bool) error {
	p.receiving.RLock()
	defer p.receiving.RUnlock()
	if p.ctx.Err() != nil || local && !p.admittedLocal(f) || !local && !p.admitted(s, f) {
		if !local {
			p.noteInboundDrop(s, f)
		}
		return sfcp.ErrAdmission
	}
	b, err := sfcp.Encode(f)
	if err != nil {
		return err
	}
	d, _ := sfcp.NewDecoder(sfcp.MaxBody)
	owned, _, err := d.Feed(b)
	if err != nil || owned == nil {
		return sfcp.ErrFrame
	}
	if !p.reserveBytes(int64(len(b))) {
		return sfcp.ErrBudget
	}
	select {
	case p.queue <- queuedPacket{s, *owned, int64(len(b)), local}:
		return nil
	default:
		p.bytes.Add(-int64(len(b)))
		return sfcp.ErrBudget
	}
}
func (p *PacketPlane) write() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case b := <-p.queue:
			p.bytes.Add(-b.size)
			if err := p.writePacket(b); err != nil {
				p.fail(err)
				return
			}
		}
	}
}

func (p *PacketPlane) writePacket(b queuedPacket) error {
	reply, err := p.writeLocked(b)
	// what a virtual owner's delivery asked to send back goes out after the
	// plane's lock is let go
	p.sendReply(reply)
	return err
}

func (p *PacketPlane) writeLocked(b queuedPacket) ([]byte, error) {
	p.flowIO.RLock()
	defer p.flowIO.RUnlock()
	if b.local && !p.admittedLocal(b.frame) || !b.local && !p.admitted(b.session, b.frame) || p.ctx.Err() != nil {
		return nil, nil
	}
	packet := b.frame.Fields[3].Value
	if src, dst, err := PacketAddresses(packet); err == nil && !b.local {
		plan := p.plan.Load()
		if e, ok := plan.Policy.byAddress[src]; ok && b.session != nil {
			if _, virtual := plan.Virtual[e.Owner]; virtual {
				// admitted: the sender is a committed candidate, so this is
				// where the user's address last came through.
				p.users.remember(src, [32]byte(b.session.Peer().Key))
			}
		}
		if e, ok := plan.Policy.byAddress[dst]; ok && plan.serves(e.Owner) {
			// For a user of a VPN app: the anchor's return path takes it, not
			// the TUN. It is delivered here or dropped, never sent on.
			return plan.Virtual[e.Owner].Deliver(packet), nil
		}
	}
	n, err := p.io.Write(packet)
	if err != nil {
		return nil, err
	}
	if n != len(packet) {
		return nil, io.ErrShortWrite
	}
	return nil, nil
}
