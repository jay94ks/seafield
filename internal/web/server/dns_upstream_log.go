// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Upstream DNS status and failure records (devel/design/upstream-dns-levels.md,
// 상태와 실패 기록): each node's sfcd keeps them itself, never in Raft. No
// tenant is the cluster view (a cluster reader: every tenant and the cluster
// apps); ?tenant= is that tenant's apps only (its Read). sfcd decides.

// webTimeMS is a Unix-ms time as RFC 3339 (UTC, milliseconds); "" for 0.
func webTimeMS(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

type dnsStatusRowView struct {
	Tenant      string `json:"tenant,omitempty"`
	App         string `json:"app,omitempty"`
	Upstream    string `json:"upstream"`
	LastOK      string `json:"lastOK,omitempty"`
	LastFailure string `json:"lastFailure,omitempty"`
	LastKind    string `json:"lastKind,omitempty"`
	RTTMS       int    `json:"rttMS"`
	Failing     uint64 `json:"failing"`
	Answered    uint64 `json:"answered"`
	Failed      uint64 `json:"failed"`
}

type dnsStatusNodeView struct {
	Node  string             `json:"node"`
	Items []dnsStatusRowView `json:"items"`
}

type dnsStatusView struct {
	Nodes   []dnsStatusNodeView `json:"nodes"`
	Missing []string            `json:"missing"`
}

func newDNSStatusView(r api.DNSUpstreamStatusReply) dnsStatusView {
	out := dnsStatusView{Nodes: []dnsStatusNodeView{}, Missing: append([]string{}, r.Missing...)}
	for _, n := range r.Nodes {
		nv := dnsStatusNodeView{Node: n.Node, Items: []dnsStatusRowView{}}
		for _, s := range n.Items {
			nv.Items = append(nv.Items, dnsStatusRowView{Tenant: s.Tenant, App: s.App, Upstream: s.Upstream, LastOK: webTimeMS(s.LastOK), LastFailure: webTimeMS(s.LastFailure),
				LastKind: s.LastKind, RTTMS: s.RTTms, Failing: s.Failing, Answered: s.Answered, Failed: s.Failed})
		}
		out.Nodes = append(out.Nodes, nv)
	}
	return out
}

// GET /dns-upstreams/status?node=&tenant= → {nodes:[{node, items}], missing}.
func (s *Server) handleDNSUpstreamStatus(w http.ResponseWriter, r *http.Request, ws *webSession) {
	q := api.DNSUpstreamStatusQuery{Node: r.URL.Query().Get("node"), Tenant: r.URL.Query().Get("tenant")}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (dnsStatusView, error) {
		v, err := c.DNSUpstreamStatus(ctx, q)
		if err != nil {
			return dnsStatusView{}, err
		}
		return newDNSStatusView(v), nil
	})
}

type dnsFailureView struct {
	ID       string `json:"id"`
	Node     string `json:"node"`
	At       string `json:"at"`
	LastAt   string `json:"lastAt"`
	Count    uint64 `json:"count"`
	Upstream string `json:"upstream"`
	Tenant   string `json:"tenant,omitempty"`
	App      string `json:"app,omitempty"`
	Kind     string `json:"kind"`
	// Name and Reason are set for kind egress-cache only: the egress
	// domain that did not resolve and the lookup's last error.
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type dnsFailuresView struct {
	Items   []dnsFailureView  `json:"items"`
	Next    string            `json:"next,omitempty"`
	Counts  map[string]uint64 `json:"counts"`
	Missing []string          `json:"missing"`
}

func newDNSFailuresView(p upstreamlog.Page) dnsFailuresView {
	out := dnsFailuresView{Items: []dnsFailureView{}, Next: p.Next, Counts: map[string]uint64{}, Missing: append([]string{}, p.Missing...)}
	for _, k := range upstreamlog.Kinds {
		out.Counts[k] = p.Counts[k]
	}
	for _, x := range p.Items {
		out.Items = append(out.Items, dnsFailureView{ID: x.ID, Node: x.Node, At: webTimeMS(x.At), LastAt: webTimeMS(x.LastAt), Count: x.Count, Upstream: x.Upstream, Tenant: x.Tenant, App: x.App, Kind: x.Kind, Name: x.Name, Reason: x.Reason})
	}
	return out
}

// parseWebTime reads an RFC 3339 time or Unix ms; "" is 0.
func parseWebTime(v string) (int64, bool) {
	if v == "" {
		return 0, true
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil && t.UnixMilli() > 0 {
		return t.UnixMilli(), true
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		return n, true
	}
	return 0, false
}

// dnsFailurePage is the default and largest failure page.
const dnsFailurePage = 50

// GET /dns-upstreams/failures?node=&tenant=&app=&upstream=&kind=&since=&until=&after=&limit=
// → {items, next?, counts:{timeout, refused, servfail, network}, missing}.
func (s *Server) handleDNSUpstreamFailures(w http.ResponseWriter, r *http.Request, ws *webSession) {
	v := r.URL.Query()
	q := api.DNSUpstreamFailuresQuery{Node: v.Get("node"), Tenant: v.Get("tenant"), App: v.Get("app"), Upstream: v.Get("upstream"), Kind: v.Get("kind"), After: v.Get("after"), Limit: dnsFailurePage}
	since, ok1 := parseWebTime(v.Get("since"))
	until, ok2 := parseWebTime(v.Get("until"))
	q.Since, q.Until = since, until
	if l := v.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > upstreamlog.MaxPage {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "limit: 1 to 100")
			return
		}
		q.Limit = n
	}
	if !ok1 || !ok2 || !q.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "since and until are RFC 3339 times (since before until), kind is timeout, refused, servfail or network, app needs tenant, after is a cursor from next")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (dnsFailuresView, error) {
		p, err := c.DNSUpstreamFailures(ctx, q)
		if err != nil {
			return dnsFailuresView{}, err
		}
		return newDNSFailuresView(p), nil
	})
}
