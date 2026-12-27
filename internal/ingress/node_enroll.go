// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// NodeEnrollPath is where a new VPS server fetches sfcd and enrolls
// (devel/design/vps-nodes.md §4). On HTTPS, for a host this ingress serves,
// the node answers it itself, with or without an app behind the host; an
// app route for it is ignored. With no handler set it answers 404.
const NodeEnrollPath = "/.well-known/sfc/node/"

// NodeEnrollHandler serves one enrollment request. source is the client
// address the connection came from; the handler decides by it alone, so
// it is never taken from a header.
type NodeEnrollHandler func(w http.ResponseWriter, r *http.Request, source netip.Addr)

type nodeEnroll struct{ serve NodeEnrollHandler }

// The limits of an enrollment request. No app's limits apply: none may
// stand behind the host.
const (
	nodeEnrollHeaderBytes = 16 << 10
	nodeEnrollBodyBytes   = 4 << 10
)

// SetNodeEnroll sets the handler (nil for none).
func (m *Manager) SetNodeEnroll(h NodeEnrollHandler) {
	m.enroll.Store(&nodeEnroll{serve: h})
}

func (m *Manager) nodeEnroll(r *http.Request) (NodeEnrollHandler, bool) {
	if !strings.HasPrefix(r.URL.Path, NodeEnrollPath) {
		return nil, false
	}
	e := m.enroll.Load()
	if r.TLS == nil || e == nil || e.serve == nil {
		return func(w http.ResponseWriter, r *http.Request, _ netip.Addr) { http.NotFound(w, r) }, true
	}
	return e.serve, true
}

// serveNodeEnroll answers the enrollment path on a host the tree owns here.
// Blocks of the node, gateway, host and source apply.
func (g *sharedGateway) serveNodeEnroll(w http.ResponseWriter, r *http.Request, rt *treeRouter, match tree.Match, name string, port uint16) {
	if !g.manager.treeOpen.Load() {
		unavailable(w, r, "ingress tree not applied")
		return
	}
	if !g.authority(w, r, rt, match, name, port) {
		return
	}
	var source netip.Addr
	if addr, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		source, _ = netip.ParseAddr(addr)
	}
	if m := g.manager.management; m != nil {
		target := RequestTarget{Route: Route{Host: name}, Source: source, Node: g.manager.node, Gateway: g.kind}
		if block, ok := m.Match(target, uint64(time.Now().Unix())); ok {
			m.CountBlock(block.ID)
			blockResponse(w, r, block)
			return
		}
	}
	if headerBytes(r) > nodeEnrollHeaderBytes {
		errorpage.Error(w, r, "request headers too large", http.StatusRequestHeaderFieldsTooLarge)
		return
	}
	enroll, ok := g.manager.nodeEnroll(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, nodeEnrollBodyBytes)
	enroll(w, r, source)
}
