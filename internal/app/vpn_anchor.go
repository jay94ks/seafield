// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
	"sync"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

// anchorPeer is a node of this network the plane has a session and an open path
// to: the key its packets arrive under (the session's own current key; the
// original owner key for an unrotated owner) and the peer itself.
type anchorPeer struct {
	Key  [32]byte
	Peer network.PacketPeer
}

// virtualPlans builds the plane's view of the virtual apps from the committed
// candidates and the paths that are open right now. Nothing in it is stored:
// when a candidate's path opens or closes, or its key rotates, the next call
// gives the next plan, and that one SetPlan is the whole of an anchor move.
//
// Current is the first candidate, in the committed order, that this node can
// reach (itself or a node with an open path). Every node applies the same
// rule to its own paths; they may differ for a while and that is harmless: a
// packet is taken from any committed candidate and is never sent on after it
// arrived. A node that is not a candidate never serves.
func virtualPlans(apps []vpnforward.AnchorApp, selfNode string, local [32]byte, peers map[string]anchorPeer, deliver func(app [32]byte) func([]byte) []byte, knows func(app [32]byte) func(netip.Addr) bool) map[[32]byte]network.VirtualPlan {
	if len(apps) == 0 {
		return nil
	}
	out := map[[32]byte]network.VirtualPlan{}
	for _, a := range apps {
		v := network.VirtualPlan{Candidates: map[[32]byte]network.PacketPeer{}}
		reachable := func(node string) bool { p, ok := peers[node]; return ok && p.Key != ([32]byte{}) }
		current, found := vpnforward.Current(a.Candidates, selfNode, reachable)
		for _, node := range a.Candidates {
			if node == selfNode {
				v.Serve = true
				continue
			}
			if p, ok := peers[node]; ok && reachable(node) {
				v.Candidates[p.Key] = p.Peer
			}
		}
		if found {
			if current == selfNode {
				v.Current = local
			} else {
				v.Current = peers[current].Key
			}
		}
		if v.Serve && deliver != nil {
			v.Deliver = deliver(a.App)
		}
		if v.Serve && knows != nil {
			v.Knows = knows(a.App)
		}
		out[a.Owner] = v
	}
	return out
}

// vpnHub is the node's anchor side of the VPN data path: the planes of the
// networks this node has, by network, and the anchor that judges what the
// users send. A node that is not a committed candidate has no anchor to
// reach (the plane never calls Deliver for it, and Inject refuses).
type vpnHub struct {
	mu     sync.Mutex
	planes map[string]*network.PacketPlane
	apps   map[[32]byte]string // app → name of its packet network
	anchor *vpnforward.Anchor
}

func newVPNHub() *vpnHub {
	return &vpnHub{planes: map[string]*network.PacketPlane{}, apps: map[[32]byte]string{}}
}

// SetAnchor sets or clears the anchor the hub's Deliver returns packets with.
func (h *vpnHub) SetAnchor(a *vpnforward.Anchor) {
	h.mu.Lock()
	h.anchor = a
	h.mu.Unlock()
}

// Plane records the running plane of a network and the apps it carries; a nil
// plane forgets both.
func (h *vpnHub) Plane(name string, p *network.PacketPlane, apps []vpnforward.AnchorApp) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, n := range h.apps {
		if n == name {
			delete(h.apps, id)
		}
	}
	delete(h.planes, name)
	if p == nil {
		return
	}
	h.planes[name] = p
	for _, a := range apps {
		h.apps[a.App] = name
	}
}

var errNoVPNPlane = &vpnforward.InjectRefused{Why: vpnforward.ReasonNoPlane}

// Inject implements vpnforward.Injector: the user's packet enters the plane of
// the app's network as its source address's endpoint.
func (h *vpnHub) Inject(app [32]byte, src netip.Addr, packet []byte) error {
	h.mu.Lock()
	p := h.planes[h.apps[app]]
	h.mu.Unlock()
	if p == nil {
		return errNoVPNPlane
	}
	return injectRefusal(p.InjectUser(src, packet))
}

// injectRefusal gives a plane's refusal one of the anchor's fixed reasons.
func injectRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.As(err, new(*network.Refused)):
		var r *network.Refused
		errors.As(err, &r)
		// the plane's reason is one of its fixed texts
		return &vpnforward.InjectRefused{Why: vpnforward.ReasonPlanePrefix + r.Reason}
	case errors.Is(err, network.ErrPolicy):
		return &vpnforward.InjectRefused{Why: vpnforward.ReasonPolicy}
	}
	return err
}

// Deliver returns the plane's delivery function for app: a packet for a user
// goes back through the anchor; the reply (ICMP) it may give is the plane's to
// send. Without an anchor the packet is dropped.
func (h *vpnHub) Deliver(app [32]byte) func([]byte) []byte {
	return func(packet []byte) []byte {
		h.mu.Lock()
		a := h.anchor
		h.mu.Unlock()
		if a == nil {
			return nil
		}
		reply, _ := a.Return(app, packet)
		return reply
	}
}

// Knows returns the plane's question for app: does the anchor hold the
// entrance of the user that has this address.
func (h *vpnHub) Knows(app [32]byte) func(netip.Addr) bool {
	return func(addr netip.Addr) bool {
		h.mu.Lock()
		a := h.anchor
		h.mu.Unlock()
		return a != nil && a.Reaches(app, addr)
	}
}

var _ vpnforward.Injector = (*vpnHub)(nil)

// vpnAnchors is the node's anchor-side hub, made on first use.
func (r *Runtime) vpnAnchors() *vpnHub {
	r.vpnHubOnce.Do(func() { r.vpnHub = newVPNHub() })
	return r.vpnHub
}

// selfNodeID is this node's ID as the committed candidate lists name it; ""
// before the engine exists (no candidate is then this node).
func (r *Runtime) selfNodeID() string {
	if e := r.Engine(); e != nil {
		return e.ObservedNodeID()
	}
	return ""
}

// virtualSource is what of the virtual plans decides whether the plane must
// be retargeted: who serves, who is current and under which keys. The
// delivery function is the same for every plan and is not part of it.
func virtualSource(plans map[[32]byte]network.VirtualPlan) []byte {
	owners := make([][32]byte, 0, len(plans))
	for o := range plans {
		owners = append(owners, o)
	}
	slices.SortFunc(owners, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
	var out []byte
	for _, o := range owners {
		v := plans[o]
		out = append(out, o[:]...)
		out = append(out, v.Current[:]...)
		if v.Serve {
			out = append(out, 1)
		} else {
			out = append(out, 0)
		}
		keys := make([][32]byte, 0, len(v.Candidates))
		for k := range v.Candidates {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
		for _, k := range keys {
			out = append(out, k[:]...)
		}
	}
	return out
}
