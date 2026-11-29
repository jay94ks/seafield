// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/engineevents"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logstore"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/moby/moby/api/types/events"
)

// Each node keeps what its containers' embedded DNS saw from the upstream
// servers (seafield.dns events on the engine feed): status in memory and
// failure records in the report database (upstreamlog). A read names a
// node or asks every full member over SFCP (dns-upstream-observe) and merges
// the answers; the asking node admitted the session.

// dnsObserve is one node-to-node read: Status, or a failure page.
type dnsObserve struct {
	Status bool   `json:",omitempty"`
	All    bool   `json:",omitempty"`
	Tenant string `json:",omitempty"`
	// Query is the failure page (Status false).
	Query upstreamlog.Query
}

func (q dnsObserve) valid() bool {
	if q.Status {
		return (q.All || q.Tenant != "") && len(q.Tenant) <= 128 && q.Query == upstreamlog.Query{}
	}
	return !q.All && q.Tenant == "" && q.Query.Valid()
}

func defaultDNSFailureKeep() time.Duration {
	d, _, _ := logstore.ParseKeep(control.DefaultDNSFailureKeep)
	return d
}

// dnsSource names the app a container belongs to from its sfc labels: a
// tenant task (workload/task/TENANT/APP/SERVICE[/NODE/rN]) or a cluster app.
func dnsSource(attrs map[string]string) (upstreamlog.Source, bool) {
	if app := attrs["org.sfc.cluster-app"]; app != "" {
		return upstreamlog.Source{App: app}, true
	}
	parts := strings.Split(attrs["org.sfc.key"], "/")
	if (len(parts) == 5 || len(parts) == 7) && parts[0] == "workload" && parts[1] == "task" && parts[2] != "" && parts[3] != "" {
		return upstreamlog.Source{Tenant: parts[2], App: parts[3]}, true
	}
	return upstreamlog.Source{}, false
}

func (r *Runtime) upstreamDNSLog() *upstreamlog.Store {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.upstreamLog
}

// upstreamDNSEvents feeds seafield.dns results into the node's log. A
// result of a container sfcd cannot place is dropped; nothing is rebuilt
// after a gap (status catches up with the next answers).
func (r *Runtime) upstreamDNSEvents() engineevents.Handler {
	return engineevents.Handler{
		Name: "dns-upstreams",
		Wants: func(m events.Message) bool {
			return m.Type == events.ContainerEventType && string(m.Action) == enginedns.Action
		},
		Handle: func(_ context.Context, rec engineevents.Record) error {
			store := r.upstreamDNSLog()
			res, ok := enginedns.Parse(rec.Event)
			src, placed := dnsSource(rec.Event.Actor.Attributes)
			if store == nil || !ok || !placed {
				return nil
			}
			changed, err := store.Observe(src, res, time.Now())
			if changed {
				r.dnsNotices().note(src.Tenant)
			}
			return err
		},
	}
}

// reconcileUpstreamDNSLog follows the cluster's FailureKeep.
func (r *Runtime) reconcileUpstreamDNSLog(v cluster.View) error {
	store := r.upstreamDNSLog()
	if store == nil {
		return nil
	}
	d, err := r.controlPolicy.DNSUpstreams(v.State)
	if err != nil {
		return err
	}
	keep, ok, err := logstore.ParseKeep(d.FailureKeep)
	if err != nil || !ok || keep == 0 {
		keep = defaultDNSFailureKeep()
	}
	return store.SetKeep(keep, time.Now())
}

func dnsObserveLocal(store *upstreamlog.Store, q dnsObserve, now time.Time) (json.RawMessage, error) {
	if store == nil {
		return nil, errors.New("upstream DNS log unavailable")
	}
	if q.Status {
		return json.Marshal(api.DNSUpstreamNodeStatus{Node: store.Node(), Items: store.Status(q.All, q.Tenant)})
	}
	p, err := store.Page(q.Query, now)
	if err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

// nodeReadDNSUpstreamObserve answers a member's read of this node's log.
// Only a current member may ask; the asking node admitted the session.
func (r *Runtime) nodeReadDNSUpstreamObserve(_ context.Context, _, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	members, memberErr := r.controlPolicy.Members(v.State)
	q, decodeErr := schema.Decode[dnsObserve](input)
	if err != nil || memberErr != nil || decodeErr != nil || !members.MemberKey(caller) || !q.valid() {
		return nil, sfcp.ErrAdmission
	}
	return dnsObserveLocal(r.upstreamDNSLog(), q, time.Now())
}

// dnsObserveNodes asks node (or every full member when "") and hands each
// answer to add; a node that cannot answer goes to missing.
func (r *Runtime) dnsObserveNodes(ctx context.Context, v cluster.View, node string, q dnsObserve, add func(string, json.RawMessage), missing func(string)) error {
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	found := false
	for _, entry := range members.Entries {
		id := entry.Peer.ID
		if !membership.FullMember(entry) || node != "" && id != node {
			continue
		}
		found = true
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil {
			missing(id)
			continue
		}
		if key == r.Identity.Public {
			data, err := dnsObserveLocal(r.upstreamDNSLog(), q, time.Now())
			if err != nil {
				missing(id)
			} else {
				add(id, data)
			}
			continue
		}
		peer, ok := r.Mesh.Peer(sfcp.Identity(key))
		if !ok || !peer.Member || peer.ID != id {
			missing(id)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reply, err := cluster.CallManagement(ctx, r.Mesh, r.commandIdentity(), r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: "dns-upstream-observe", Input: raw})
			if err != nil {
				missing(id)
				return
			}
			add(id, reply.Data)
		}()
	}
	wg.Wait()
	if node != "" && !found {
		return upstreamlog.ErrInvalid
	}
	return nil
}

// dnsUpstreamStatus is userauth's DNSUpstreamStatus.
func (r *Runtime) dnsUpstreamStatus(ctx context.Context, v cluster.View, q api.DNSUpstreamStatusQuery) (api.DNSUpstreamStatusReply, error) {
	var mu sync.Mutex
	out := api.DNSUpstreamStatusReply{Nodes: []api.DNSUpstreamNodeStatus{}}
	miss := func(n string) { mu.Lock(); out.Missing = append(out.Missing, n); mu.Unlock() }
	err := r.dnsObserveNodes(ctx, v, q.Node, dnsObserve{Status: true, All: q.Tenant == "", Tenant: q.Tenant}, func(n string, data json.RawMessage) {
		s, err := schema.Decode[api.DNSUpstreamNodeStatus](data)
		if err != nil || s.Node != n || !dnsStatusFor(s.Items, q.Tenant) {
			miss(n)
			return
		}
		mu.Lock()
		out.Nodes = append(out.Nodes, s)
		mu.Unlock()
	}, miss)
	if err != nil {
		return api.DNSUpstreamStatusReply{}, err
	}
	slices.SortFunc(out.Nodes, func(a, b api.DNSUpstreamNodeStatus) int { return strings.Compare(a.Node, b.Node) })
	slices.Sort(out.Missing)
	return out, nil
}

// dnsStatusFor accepts a node's rows only within the asked tenant.
func dnsStatusFor(items []upstreamlog.Status, tenant string) bool {
	if len(items) > upstreamlog.MaxStatus {
		return false
	}
	for _, s := range items {
		if s.Upstream == "" || tenant != "" && s.Tenant != tenant {
			return false
		}
	}
	return true
}

// dnsUpstreamFailures is userauth's DNSUpstreamFailures.
func (r *Runtime) dnsUpstreamFailures(ctx context.Context, v cluster.View, q upstreamlog.Query) (upstreamlog.Page, error) {
	if !q.Valid() {
		return upstreamlog.Page{}, upstreamlog.ErrInvalid
	}
	var mu sync.Mutex
	pages := []upstreamlog.Page{}
	add := func(p upstreamlog.Page) { mu.Lock(); pages = append(pages, p); mu.Unlock() }
	err := r.dnsObserveNodes(ctx, v, q.Node, dnsObserve{Query: q}, func(n string, data json.RawMessage) {
		add(peerDNSFailures(data, n, q))
	}, func(n string) { add(upstreamlog.Page{Missing: []string{n}}) })
	if err != nil {
		return upstreamlog.Page{}, err
	}
	return upstreamlog.Merge(pages, q.Limit), nil
}

// peerDNSFailures accepts a node's answer only as its own records matching
// the query, within its size and newest-first order.
func peerDNSFailures(data []byte, node string, q upstreamlog.Query) upstreamlog.Page {
	missing := upstreamlog.Page{Missing: []string{node}}
	p, err := schema.Decode[upstreamlog.Page](data)
	if err != nil || len(p.Items) > q.Limit || len(p.Missing) != 0 {
		return missing
	}
	after, has, _ := upstreamlog.ParseCursor(q.After)
	for i, rec := range p.Items {
		if !rec.Valid() || rec.Node != node || !q.AllTenants && rec.Tenant != q.Tenant || has && !upstreamlog.Before(upstreamlog.Of(rec), after) || i > 0 && !upstreamlog.Before(upstreamlog.Of(rec), upstreamlog.Of(p.Items[i-1])) {
			return missing
		}
	}
	for k := range p.Counts {
		if !slices.Contains(upstreamlog.Kinds, k) {
			return missing
		}
	}
	if p.Items == nil {
		p.Items = []upstreamlog.Record{}
	}
	return p
}

func (r *Runtime) openUpstreamDNSLog(node string) {
	store, err := upstreamlog.Open(r.reports, node, defaultDNSFailureKeep())
	if err != nil {
		logsub.Warnf(logsub.DNS, "upstream DNS log not kept: %v", err)
		return
	}
	r.mu.Lock()
	r.upstreamLog = store
	r.mu.Unlock()
}

// dnsNoticeEvery bounds how often one tenant's change notice is sent.
const dnsNoticeEvery = time.Second

// dnsNoticer turns status changes into node observations (DNSUpstream),
// at most one per tenant per dnsNoticeEvery: the first change goes at
// once, later ones within the window wait for its end. The observation
// reaches every reader over the obs topic family, and the web's live view
// re-reads the node's status and failures.
type dnsNoticer struct {
	mu      sync.Mutex
	last    map[string]time.Time
	pending map[string]bool
	send    func(tenant string, now time.Time)
	after   func(time.Duration, func())
}

func (r *Runtime) dnsNotices() *dnsNoticer {
	r.dnsNoticeOnce.Do(func() {
		r.dnsNotice = &dnsNoticer{last: map[string]time.Time{}, pending: map[string]bool{}, send: r.sendDNSUpstreamNotice,
			after: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
	})
	return r.dnsNotice
}

func (n *dnsNoticer) note(tenant string) {
	now := time.Now()
	n.mu.Lock()
	if n.pending[tenant] {
		n.mu.Unlock()
		return
	}
	if wait := dnsNoticeEvery - now.Sub(n.last[tenant]); wait > 0 {
		n.pending[tenant] = true
		n.mu.Unlock()
		n.after(wait, func() {
			n.mu.Lock()
			delete(n.pending, tenant)
			n.last[tenant] = time.Now()
			n.mu.Unlock()
			n.send(tenant, time.Now())
		})
		return
	}
	n.last[tenant] = now
	n.mu.Unlock()
	n.send(tenant, now)
}

// sendDNSUpstreamNotice stores this node's DNSUpstream observation for
// tenant with the next Sequence.
func (r *Runtime) sendDNSUpstreamNotice(tenant string, now time.Time) {
	if err := r.recordDNSUpstreamNotice(tenant, now); err != nil {
		logsub.Warnf(logsub.DNS, "upstream DNS change notice not sent: tenant=%q error=%v", tenant, err)
	}
}

func (r *Runtime) recordDNSUpstreamNotice(tenant string, now time.Time) error {
	e := r.Engine()
	if r.reports == nil || e == nil {
		return observability.ErrReport
	}
	v, err := e.Read(r.ctx, false)
	if err != nil {
		return err
	}
	directory, err := r.controlPolicy.Members(v.State)
	if err != nil || !directory.MemberKey(r.Identity.Public) {
		return observability.ErrReport
	}
	at := uint64(now.UnixMilli())
	report := observability.Report{Kind: "node-observation", Schema: 1, Cluster: r.controlPolicy.Cluster, Node: e.ObservedNodeID(), Key: r.Identity.Public, Index: v.State.Index(), At: at,
		DNSUpstream: &observability.DNSUpstream{Tenant: tenant, Sequence: 1, ChangedAt: at}}
	key := "node-observation/" + report.Node + "/" + report.Source()
	r.reportMu.Lock()
	defer r.reportMu.Unlock()
	if old, err := r.reports.GetBounded(key, observability.MaxReportBytes); err == nil {
		if previous, err := observability.Decode(old); err == nil && previous.DNSUpstream != nil && previous.Key == report.Key {
			if previous.At >= at || previous.DNSUpstream.Sequence == math.MaxUint64 {
				return observability.ErrReport
			}
			report.DNSUpstream.Sequence = previous.DNSUpstream.Sequence + 1
		}
	} else if !errors.Is(err, storage.ErrMissing) {
		return err
	}
	report.Signature = ed25519.Sign(r.Identity.Private, observability.SigningBytes(report))
	if !report.Valid() {
		return observability.ErrReport
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return r.storeValidatedNodeObservation(report, raw)
}

// egressLookupFailed records that sfcd could not resolve a domain of an
// app's egress allow list (kind egress-cache) and tells the tenant's DNS
// readers when that started a new record. Without the log it is only the
// sfcd log line.
func (r *Runtime) egressLookupFailed(src upstreamlog.Source, upstream, name, reason string) {
	store := r.upstreamDNSLog()
	if store == nil {
		return
	}
	changed, err := store.ObserveEgress(src, upstream, name, reason, time.Now())
	if err != nil {
		logsub.Warnf(logsub.DNS, "egress-cache: record failure of %s: %v", name, err)
	}
	if changed {
		r.dnsNotices().note(src.Tenant)
	}
}
