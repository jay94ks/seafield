// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// compiledRoutable is a Routable node built for this tree revision.
type compiledRoutable struct {
	handler tree.Handler
	kind    tree.Kind
	err     error
}

// compileRoutables builds every code-driven node of v. A node whose kind
// this binary does not have, or whose Compile fails, answers no-target.
func compileRoutables(v *tree.View) map[string]compiledRoutable {
	out := map[string]compiledRoutable{}
	for id, n := range v.Nodes {
		if n.Point == nil || n.Point.Routable == nil {
			continue
		}
		h, k, err := v.CompileNode(id)
		if h == nil && err == nil {
			continue // a built-in host or path kind: the tree's own matching
		}
		out[id] = compiledRoutable{handler: h, kind: k, err: err}
	}
	return out
}

// treeExchange is one request on the tree: the match, and what an error
// rule set for the slot that answers instead.
type treeExchange struct {
	g     *sharedGateway
	rt    *treeRouter
	match tree.Match
	name  string
	port  uint16
	// override is the status an error rule's type branch asks for;
	// replyStatus the failed status a redirect may name ({status}).
	override, replyStatus int
	w                     http.ResponseWriter
	r                     *http.Request
	routableKind          tree.Kind
	// chosen is the entry picked for the request, while one was.
	chosen string
}

// routable runs the Routable the request reached. reserved is the ACME
// place: no off, hold or error rule applies to it.
func (x *treeExchange) routable(w http.ResponseWriter, r *http.Request, reserved bool) {
	c := x.rt.routables[x.match.Routable]
	if !reserved {
		voted := false
		for _, id := range x.match.Chain {
			if n := x.rt.view.Nodes[id]; n != nil && n.Point != nil && n.Point.Off {
				voted = true
			}
		}
		if voted {
			status, _ := x.rt.disabledStatus(x.match, tree.Slot{}, false)
			if x.recover(w, r, "", "disabled", status, nil) {
				return
			}
			errorpage.Error(w, r, http.StatusText(status), status)
			return
		}
	}
	noTarget := func() {
		status, _ := x.rt.disabledStatus(x.match, tree.Slot{}, false)
		if !reserved && x.recover(w, r, "", "no-target", status, nil) {
			return
		}
		errorpage.Error(w, r, http.StatusText(status), status)
	}
	if c.handler == nil || c.err != nil {
		noTarget()
		return
	}
	action, err := c.handler.Handle(&tree.Request{HTTP: r, Rest: x.match.Rest, Port: x.port})
	if err != nil || action == nil {
		// A handler's refusal (registryroute.NoTarget and the like) ends
		// the request at once as no-target.
		noTarget()
		return
	}
	x.w, x.r, x.routableKind = w, r, c.kind
	if err := action.Execute(x); err != nil {
		noTarget()
	}
}

// Exchange for Routable actions.

func (x *treeExchange) Writer() http.ResponseWriter { return x.w }
func (x *treeExchange) Request() *http.Request      { return x.r }

// Descend answers from a child slot of the Routable's node; a child
// mappable is not walked further (no Routable uses it yet).
func (x *treeExchange) Descend(child string) error {
	slot, ok := x.rt.view.Tree().Slots[child]
	if !ok {
		return errors.New("ingress: routable child is not a slot")
	}
	x.slot(x.w, x.r, slot, true)
	return nil
}

// Backend proxies to a Routable's backend (ToBackend).
func (x *treeExchange) Backend(b tree.ToBackend) error {
	addr, err := netip.ParseAddr(b.Address)
	if err != nil || b.Port == 0 || b.TLS != nil && !validBackendServer(b.TLS.ServerName) {
		return ErrRoute
	}
	var limits *RouteLimits
	if len(b.Limits) != 0 {
		var l RouteLimits
		check := l
		if json.Unmarshal(b.Limits, &l) != nil {
			return ErrRoute
		}
		// Requests 0 is unset here: a Routable backend has no listener
		// budget of its own (registryroute.ValidLimits).
		check = l
		check.Requests = max(check.Requests, 1)
		if check.Validate(1024) != nil {
			return ErrRoute
		}
		limits = &l
	}
	w, r := x.w, x.r
	if limits != nil && r.ContentLength > limits.BodyBytes {
		errorpage.Error(w, r, "request body too large", http.StatusRequestEntityTooLarge)
		return nil
	}
	timeout := routableTimeout
	if limits != nil && limits.TimeoutMS > 0 {
		timeout = time.Duration(limits.TimeoutMS) * time.Millisecond
	}
	ctx, cancelCause := context.WithCancelCause(r.Context())
	cancel := func() { cancelCause(nil) }
	defer cancel()
	clock := newRouteClock(timeout, cancelCause)
	defer clock.stop()
	unblock := func() {}
	defer func() { unblock() }()
	// Limits.IdleMS ends the request when no bytes move either way.
	var idle *idleWatch
	if limits != nil {
		idle = newIdleWatch(time.Duration(limits.IdleMS)*time.Millisecond, cancelCause)
		defer idle.stop()
	}
	// The response header wait (Limits.ResponseMS) ends the request when
	// it passes before the backend answers.
	var headerWait *time.Timer
	if limits != nil && limits.ResponseMS > 0 {
		headerWait = time.AfterFunc(time.Duration(limits.ResponseMS)*time.Millisecond, cancel)
		defer headerWait.Stop()
	}
	name := ""
	if b.TLS != nil {
		name = b.TLS.ServerName
	}
	target := &url.URL{Scheme: "http", Host: netip.AddrPortFrom(addr, b.Port).String()}
	if name != "" {
		target.Scheme = "https"
	}
	rest := x.match.Rest
	reserved := x.routableKind.Family() == tree.KindACME.Family()
	responseCopy := &responseBuffers{large: &routableBuffers}
	proxy := &httputil.ReverseProxy{BufferPool: responseCopy, Transport: x.g.manager.routableTransport(name), ErrorLog: log.New(io.Discard, "", 0), FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = target.Scheme, target.Host
			if !b.KeepPath {
				p.Out.URL.Path, p.Out.URL.RawPath = rest, ""
			}
			p.Out.Host = p.In.Host
			p.Out.Header.Del("Forwarded")
			if b.ForwardedFor {
				p.SetXForwarded()
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if headerWait != nil {
				headerWait.Stop()
			}
			responseCopy.realtime = eventStream(resp)
			if responseCopy.realtime || resp.StatusCode == http.StatusSwitchingProtocols {
				clock.hold()
			}
			if resp.StatusCode != http.StatusSwitchingProtocols {
				unblock = unblockWrites(ctx, w, nil)
			}
			if resp.StatusCode == http.StatusSwitchingProtocols {
				watchUpgrade(resp, idle)
			} else if reserved {
				resp.Body = http.MaxBytesReader(nil, resp.Body, acmeResponseBytes)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			code := http.StatusBadGateway
			if ctx.Err() != nil {
				code = http.StatusGatewayTimeout
			}
			errorpage.Error(w, r, http.StatusText(code), code)
		},
	}
	if limits != nil {
		r.Body = &metricBody{ReadCloser: http.MaxBytesReader(w, r.Body, limits.BodyBytes), idle: idle}
	}
	w = &metricResponse{ResponseWriter: w, idle: idle, clock: clock}
	proxy.ServeHTTP(w, r.WithContext(ctx))
	return nil
}

// routableBuffers are the copy buffers of Routable backend requests.
var routableBuffers copyPool

// routableTimeout bounds a Routable backend request without Limits.
const routableTimeout = 60 * time.Second

// routableTransport is the pooled transport to Routable backends, one per
// TLS server name ("" for plain). TLS leaves are checked against the
// store certificates of the name, never system trust (BackendTLS).
func (m *Manager) routableTransport(name string) http.RoundTripper {
	m.routableMu.Lock()
	defer m.routableMu.Unlock()
	if t, ok := m.routableTransports[name]; ok {
		return t
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	t := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, ResponseHeaderTimeout: 30 * time.Second, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10}
	if name != "" {
		trust, parent := &m.backendTrust, m.ctx
		t.TLSClientConfig = &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errBackendCertificate
			}
			ctx, cancel := context.WithTimeout(parent, 6*time.Second)
			defer cancel()
			return trust.verify(ctx, name, cs.PeerCertificates[0].Raw)
		}}
		t.TLSHandshakeTimeout = 5 * time.Second
	}
	if m.routableTransports == nil {
		m.routableTransports = map[string]*http.Transport{}
	}
	m.routableTransports[name] = t
	return t
}

// upgrade is a plain port's 308 to its secured sibling (Port.Upgrade).
// The default group's certificate-driven upgrade follows the host's
// certificates (P3); an explicit Upgrade works now. The ACME HTTP-01
// path stays on plain HTTP (X8 step 6): certificate automation answers
// it there, and a redirect would send the CA to a host that may have no
// certificate yet.
func (rt *treeRouter) upgrade(m tree.Match, port uint16, r *http.Request, name string) (string, bool) {
	if m.Port == "" || r.TLS != nil || strings.HasPrefix(r.URL.Path, ACMEChallengePath) {
		return "", false
	}
	n := rt.view.Nodes[m.Port]
	if n == nil || n.Point == nil {
		return "", false
	}
	var secured uint16
	on := false
	for _, p := range n.Point.Ports {
		if p.Number == port && p.Upgrade != nil && *p.Upgrade && !p.Secured {
			on = true
		}
		if p.Secured && secured == 0 {
			secured = p.Number
		}
	}
	if !on {
		return "", false
	}
	authority := name
	if secured != 0 && secured != 443 {
		authority = net.JoinHostPort(name, strconv.Itoa(int(secured)))
	}
	return "https://" + authority + r.URL.RequestURI(), true
}

// Error rules (devel/design/ingress-tree/hosts.md, error 가로채기).

// ruleFailure names an instance failure the way error rules match it.
func ruleFailure(kind string) string {
	switch kind {
	case "":
		return ""
	case "upstream-dial", "upstream-dial-timeout":
		return "upstream-dial"
	case "upstream-timeout", "request-deadline", "request-idle":
		return "timeout"
	case "route-requests-limit", "request-body-limit":
		return "limit"
	case "backends-empty", "balance-restore", "balance-save":
		return "no-target"
	}
	return "upstream"
}

// ruleChain is where error rules are read, child to parent: the slot,
// then the mappables passed.
func (rt *treeRouter) ruleChain(m tree.Match, slot string) [][]tree.ErrorRule {
	var out [][]tree.ErrorRule
	if s, ok := rt.view.Tree().Slots[slot]; ok && len(s.Errors) != 0 {
		out = append(out, s.Errors)
	}
	for i := len(m.Chain) - 1; i >= 0; i-- {
		if n := rt.view.Nodes[m.Chain[i]]; n != nil && n.Point != nil && len(n.Point.Errors) != 0 {
			out = append(out, n.Point.Errors)
		}
	}
	return out
}

// minimalErrors reports whether a port mappable on the way has
// "오류 정보 노출 최소화" on: app 4xx/5xx bodies become the Seafield page.
func (rt *treeRouter) minimalErrors(m tree.Match) bool {
	for _, id := range m.Chain {
		if n := rt.view.Nodes[id]; n != nil && n.Point != nil && n.Point.MinimalErrors {
			return true
		}
	}
	return false
}

func (rt *treeRouter) hasErrorRules(m tree.Match, slot string, own []FileRule) bool {
	return len(own) != 0 || len(rt.ruleChain(m, slot)) != 0
}

// findRule is the first rule, child to parent, that matches the ingress
// failure or the status (an ingress failure also has its status, so `5xx`
// covers an app that is down).
func (rt *treeRouter) findRule(m tree.Match, slot, failure string, status int, own []FileRule) *tree.ErrorRule {
	for _, rules := range append(rt.ruleChain(m, slot), asRules(own)) {
		for i := range rules {
			if ruleMatches(rules[i], failure, status) {
				return &rules[i]
			}
		}
	}
	return nil
}

func ruleMatches(rule tree.ErrorRule, failure string, status int) bool {
	for _, m := range rule.Match {
		switch {
		case failure != "" && m == failure:
			return true
		case status < 400:
		case len(m) == 3 && strings.HasSuffix(m, "xx") && m[0] >= '1' && m[0] <= '5':
			if status/100 == int(m[0]-'0') {
				return true
			}
		case strings.Contains(m, "-"):
			lo, hi, _ := strings.Cut(m, "-")
			a, e1 := strconv.Atoi(lo)
			b, e2 := strconv.Atoi(hi)
			if e1 == nil && e2 == nil && status >= a && status <= b {
				return true
			}
		default:
			if n, err := strconv.Atoi(m); err == nil && n == status {
				return true
			}
		}
	}
	return false
}

// recover hands a failed request to the slot the first matching rule
// names (by the response type, then the rule's To). It reports false when
// no rule or target applies: the caller answers as it would have.
func (x *treeExchange) recover(w http.ResponseWriter, r *http.Request, slot, failure string, status int, upstream http.Header) bool {
	own := x.ownRules(slot)
	rule := x.rt.findRule(x.match, slot, failure, status, own)
	if rule == nil {
		return false
	}
	if f, ok := fileRule(own, rule.To); ok {
		return x.answerFileRule(w, r, slot, status, upstream, f)
	}
	to, override := rule.To, 0
	media := ""
	if upstream != nil {
		media, _, _ = mime.ParseMediaType(upstream.Get("Content-Type"))
	}
	for _, t := range rule.Types {
		if typeMatches(t.Media, media, r.Header.Get("Accept")) {
			to, override = t.To, t.Status
			break
		}
	}
	if to == tree.ErrorTargetSeafield {
		code := status
		if override != 0 {
			code = override
		}
		keepProtocolHeaders(w.Header(), upstream)
		errorpage.Error(w, r, http.StatusText(code), code)
		return true
	}
	target, ok := x.rt.errorTarget(x.match, slot, to)
	if to == "" || !ok {
		return false
	}
	y := *x
	y.override, y.replyStatus = override, status
	y.slot(w, r, target, false)
	return true
}

// answerFileRule answers a failed request by a rule of the app's own line. A
// target that is not there leaves the answer to the caller, and what a
// target answers starts no rule again.
func (x *treeExchange) answerFileRule(w http.ResponseWriter, r *http.Request, slot string, status int, upstream http.Header, f FileRule) bool {
	keepProtocolHeaders(w.Header(), upstream)
	at := x.rt.view.Tree().Slots[slot]
	switch {
	case f.Seafield:
		errorpage.Error(w, r, http.StatusText(status), status)
		return true
	case f.Static != nil:
		at.Kind, at.Static = tree.SlotStatic, f.Static
		serveStatic(w, r, at, 0)
		return true
	case f.Target != nil:
		return x.fileStandIn(w, r, at, upstream != nil, *f.Target)
	}
	return false
}

// fileStandIn sends a failed request to the target of a file rule, whatever
// holds or turns off the address it was asked for. dispatched says an app
// already had the request: its body is gone, so the target gets none.
func (x *treeExchange) fileStandIn(w http.ResponseWriter, r *http.Request, at tree.Slot, dispatched bool, target tree.Target) bool {
	rt, m := x.rt, x.g.manager
	stand := tree.Slot{ID: at.ID + "\x00errors", Address: at.Address, Kind: tree.SlotBalance,
		Entries: []tree.Entry{{ID: tree.EntryID(target), Target: target}}}
	// The remembered target of the address stays the app's own.
	stand.Address.Path += "\x00errors"
	now := uint64(time.Now().Unix())
	binding, route, _, ok := rt.pick(m, r, stand, x.g.kind, now)
	if !ok {
		return false
	}
	if conn, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok && !conn.assign(binding.instance, m.maxConnections(binding.spec)) {
		errorpage.Error(w, r, "ingress connection capacity", 503)
		return true
	}
	_, off := rt.disabled(x.match, at, m.slotHeld(at.ID, "", now))
	ctx := context.WithValue(r.Context(), gatewayRequestKey{}, gatewayRequest{Gateway: x.g.kind, Route: route.ID, Tree: &route, Failure: new(string), Turned: m.turnedFileStandIn(at.ID, x.match.Chain, off)})
	next := r.WithContext(ctx)
	if dispatched {
		next = r.Clone(ctx)
		next.Body, next.ContentLength, next.TransferEncoding, next.Trailer = http.NoBody, 0, nil, nil
		next.Header.Del("Content-Length")
		next.Header.Del("Expect")
	}
	binding.instance.ServeHTTP(w, next)
	return true
}

// errorTarget finds the slot an error rule names: a slot ID, or an
// internal slot's Name inside the request's host.
func (rt *treeRouter) errorTarget(m tree.Match, from, to string) (tree.Slot, bool) {
	slots := rt.view.Tree().Slots
	if s, ok := slots[to]; ok {
		return s, true
	}
	host := ""
	if s, ok := slots[from]; ok {
		host = s.Address.Host
	} else if len(m.Chain) != 0 {
		if n := rt.view.Nodes[m.Chain[0]]; n != nil {
			host = n.Address.Host
		}
	}
	for _, s := range slots {
		if s.Internal && s.Name == to && (host == "" || s.Address.Host == host || strings.HasSuffix(host, "."+s.Address.Host)) {
			return s, true
		}
	}
	return tree.Slot{}, false
}

// typeMatches matches a media pattern (`application/json`,
// `application/*+json`, `text/*`, `*/*`) against the response type, or,
// when there is none, against the request's Accept list.
func typeMatches(pattern, media, accept string) bool {
	if media != "" {
		return mediaMatch(pattern, media)
	}
	for _, part := range strings.Split(accept, ",") {
		t, _, _ := mime.ParseMediaType(strings.TrimSpace(part))
		if t != "" && (mediaMatch(pattern, t) || t == "*/*" && pattern == "*/*") {
			return true
		}
	}
	return false
}

func mediaMatch(pattern, media string) bool {
	pattern, media = strings.ToLower(pattern), strings.ToLower(media)
	ok, err := path.Match(pattern, media)
	return err == nil && ok
}

// interceptWriter holds back a response whose status an error rule takes:
// its headers and body are dropped before a byte reaches the client.
type interceptWriter struct {
	w           http.ResponseWriter
	header      http.Header
	decide      func(status int, h http.Header) bool
	wrote       bool
	intercepted bool
	status      int
	mu          sync.Mutex
}

func (i *interceptWriter) Header() http.Header { return i.header }

func (i *interceptWriter) WriteHeader(code int) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.wrote {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		copyHeader(i.w.Header(), i.header)
		i.w.WriteHeader(code)
		return
	}
	i.wrote, i.status = true, code
	if code >= 400 && i.decide(code, i.header) {
		i.intercepted = true
		return
	}
	copyHeader(i.w.Header(), i.header)
	i.w.WriteHeader(code)
}

func (i *interceptWriter) Write(b []byte) (int, error) {
	if !i.wrote {
		i.WriteHeader(http.StatusOK)
	}
	if i.intercepted {
		return len(b), nil
	}
	return i.w.Write(b)
}

func (i *interceptWriter) Flush() {
	if i.wrote && !i.intercepted {
		_ = http.NewResponseController(i.w).Flush()
	}
}

// Unwrap lets the proxy reach the connection (upgrades, deadlines).
func (i *interceptWriter) Unwrap() http.ResponseWriter { return i.w }

// protocolHeaders are the headers of a held-back app error that the
// client needs to act on the status (a 401 challenge, a 503 retry time, a
// 405 method list, a 416 range); the Seafield page keeps them and drops
// the rest of the app's reply.
var protocolHeaders = []string{"WWW-Authenticate", "Proxy-Authenticate", "Retry-After", "Allow", "Content-Range"}

func keepProtocolHeaders(dst, src http.Header) {
	for _, k := range protocolHeaders {
		if v := src.Values(k); len(v) != 0 {
			dst[k] = v
		}
	}
}

func copyHeader(dst, src http.Header) {
	for k, v := range src {
		dst[k] = v
	}
}
