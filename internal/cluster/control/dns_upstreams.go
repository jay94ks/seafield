// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/logstore"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network/services"
)

// DNSUpstreamsKey is the cluster's and every tenant's upstream DNS setting
// (devel/design/upstream-dns-levels.md). The app level is the app's own
// x-sfc.dns; a network that picks its own list keeps it in its managed DNS
// policy. Nothing here is per server.
const DNSUpstreamsKey = "control/dns-upstreams"

// DNSUpstreamsAction changes one level: payload DNSUpstreamsChange,
// Change.Expected the revision of that level as read.
const DNSUpstreamsAction = "configure-dns-upstreams"

// DefaultDNSFailureKeep is how long each server keeps upstream failures
// before anyone changes it (Jay 2026-11-28 23:32 KST).
const DefaultDNSFailureKeep = "7d"

// DNSUpstreamsChange is one delta against the cluster record (Tenant "")
// or a tenant record (contract section 5: scope, delta). FailureKeep is
// cluster only. Change.Expected is that record's revision as read.
type DNSUpstreamsChange struct {
	Tenant      string           `json:",omitempty"`
	Change      netpolicy.Change `json:",omitempty"`
	FailureKeep string           `json:",omitempty"`
}

// DNSUpstreamsLast is the last committed change, kept for its event. A
// change made by a tenant's deletion (TenantGone) has no Origin: it is no
// user's DNS change and emits no event of this book (the catalog command
// that deleted the tenant has its own).
type DNSUpstreamsLast struct {
	Origin     *UserOperation `json:",omitempty"`
	Tenant     string         `json:",omitempty"`
	TenantGone bool           `json:",omitempty"`
	From, To   uint64
}

func (l DNSUpstreamsLast) valid(cluster [32]byte, adopted map[string]PolicyAdopted) bool {
	if l.TenantGone {
		return l.Origin == nil && l.Tenant == ""
	}
	if l.Origin == nil || l.Origin.VerifyOriginal(cluster) != nil {
		return false
	}
	if l.Origin.Change.Action == AdoptDNSUpstreamsAction {
		return policyAdoptOrigin(*l.Origin, dnsUpstreamsRecord(l.Tenant), adopted)
	}
	return l.Origin.Change.Action == DNSUpstreamsAction
}

// dnsUpstreamsRecord is the record name of a level (Tenant "" is the cluster).
func dnsUpstreamsRecord(tenant string) string {
	if tenant == "" {
		return "cluster"
	}
	return "tenant/" + tenant
}

// The book is one checkpoint holding the records `cluster` and
// `tenant/<t>` (contract section 4), each with its own revision (the book
// revision of its last change).
type dnsUpstreamsCheckpoint struct {
	Schema      uint8
	Cluster     [32]byte
	Revision    uint64
	Records     map[string]netpolicy.LevelRecord
	FailureKeep string
	// Adopted is what an export's item made of a record, by record name.
	Adopted map[string]PolicyAdopted `json:",omitempty"`
	Last    DNSUpstreamsLast
}

// DNSUpstreams is the committed book.
type DNSUpstreams struct {
	Revision    uint64
	Global      netpolicy.LevelRecord
	FailureKeep string
	Tenants     map[string]netpolicy.LevelRecord
	Adopted     map[string]PolicyAdopted
}

func (d DNSUpstreams) tenant(t string) netpolicy.LevelRecord { return d.Tenants[t] }

func (d DNSUpstreams) records() map[string]netpolicy.LevelRecord {
	out := make(map[string]netpolicy.LevelRecord, len(d.Tenants)+1)
	out["cluster"] = d.Global
	for t, r := range d.Tenants {
		out["tenant/"+t] = r
	}
	return out
}

// DNSUpstreams reads the book; before its first change the cluster record
// is netpolicy.DefaultDNSCluster (the server's own resolver).
func (p Policy) DNSUpstreams(s state.State) (DNSUpstreams, error) {
	d, _, err := p.dnsUpstreams(s)
	return d, err
}

func (p Policy) dnsUpstreams(s state.State) (DNSUpstreams, DNSUpstreamsLast, error) {
	raw, revision, err := readCheckpoint(s, DNSUpstreamsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return DNSUpstreams{}, DNSUpstreamsLast{}, err
	}
	if raw == nil {
		return DNSUpstreams{Global: netpolicy.DefaultDNSCluster(), FailureKeep: DefaultDNSFailureKeep, Tenants: map[string]netpolicy.LevelRecord{}}, DNSUpstreamsLast{}, nil
	}
	var disk dnsUpstreamsCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || disk.Last.To != revision || disk.Last.From >= revision || !disk.Last.valid(p.Cluster, disk.Adopted) || !validFailureKeep(disk.FailureKeep) {
		return DNSUpstreams{}, DNSUpstreamsLast{}, ErrCatalog
	}
	out := DNSUpstreams{Revision: revision, FailureKeep: disk.FailureKeep, Tenants: map[string]netpolicy.LevelRecord{}, Adopted: disk.Adopted}
	global, ok := disk.Records["cluster"]
	if !ok {
		return DNSUpstreams{}, DNSUpstreamsLast{}, ErrCatalog
	}
	for key, r := range disk.Records {
		level, tenant := netpolicy.Cluster, ""
		if key != "cluster" {
			t, found := strings.CutPrefix(key, "tenant/")
			if !found || !validID(t) || r.Revision == 0 {
				return DNSUpstreams{}, DNSUpstreamsLast{}, ErrCatalog
			}
			level, tenant = netpolicy.Tenant, t
		}
		// Each record is checked on its own; a deny added later above it
		// only drops an entry from the effective list.
		// Shape only: the address class table may grow within a major and
		// must not make a stored record unreadable (classes apply to edits).
		if netpolicy.DNS.Stored(level, r) != nil || r.Revision > revision {
			return DNSUpstreams{}, DNSUpstreamsLast{}, ErrCatalog
		}
		if tenant != "" {
			out.Tenants[tenant] = r
		}
	}
	for key := range disk.Adopted {
		if t, found := strings.CutPrefix(key, "tenant/"); key != "cluster" && (!found || !validID(t)) {
			return DNSUpstreams{}, DNSUpstreamsLast{}, ErrCatalog
		}
	}
	out.Global = global
	return out, disk.Last, nil
}

// validFailureKeep is a logs.keep duration of one hour to a year;
// "forever" is refused, failures must not grow without bound.
func validFailureKeep(v string) bool {
	d, ok, err := logstore.ParseKeep(v)
	return err == nil && ok && strings.TrimSpace(v) == v && d >= time.Hour && d <= 366*24*time.Hour
}

func (p Policy) writeDNSUpstreams(s state.State, d DNSUpstreams, last DNSUpstreamsLast) (map[string][]byte, state.Code) {
	raw, err := json.Marshal(dnsUpstreamsCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: d.Revision, Records: d.records(), FailureKeep: d.FailureKeep, Adopted: d.Adopted, Last: last})
	if err != nil || len(raw) > 1<<20 {
		return nil, state.ConditionFailed
	}
	return writeCheckpoint(s, DNSUpstreamsKey, p.Cluster, p.TrustRoot, d.Revision, raw)
}

func (p Policy) reduceDNSUpstreams(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != DNSUpstreamsKey {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || op.Change.Action != DNSUpstreamsAction && op.Change.Action != AdoptDNSUpstreamsAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptDNSUpstreamsAction {
		return p.adoptDNSUpstreams(s, users, op)
	}
	var change DNSUpstreamsChange
	if canonical(op.Change.Payload, &change) != nil {
		return nil, state.Invalid
	}
	current, _, err := p.dnsUpstreams(s)
	if err != nil {
		return nil, state.Invalid
	}
	if change.Tenant != "" {
		if _, ok := users.Tenant(change.Tenant); !ok {
			return nil, state.Invalid
		}
	}
	next, err := current.Apply(change, op.Change.Expected)
	if errors.Is(err, ErrDNSUpstreamsRevision) {
		return nil, state.ConditionFailed
	}
	if err != nil {
		return nil, state.Invalid
	}
	return p.writeDNSUpstreams(s, next, DNSUpstreamsLast{Origin: &op, Tenant: change.Tenant, From: current.Revision, To: next.Revision})
}

// ErrDNSUpstreamsRevision is a change read at an older revision of its
// record (CONFLICT).
var ErrDNSUpstreamsRevision = errors.New("dns upstreams: record changed since read")

// Apply is the book after change, read at expected (the record's
// revision). The reducer and a reader that wants the same refusal before
// signing both use it; refusals are *netpolicy.Error or
// ErrDNSUpstreamsRevision. An add is refused for a deny at its own level
// or above (contract section 3.1).
func (d DNSUpstreams) Apply(change DNSUpstreamsChange, expected uint64) (DNSUpstreams, error) {
	if d.Revision == ^uint64(0) {
		return d, ErrCatalog
	}
	next := DNSUpstreams{Revision: d.Revision + 1, Global: d.Global, FailureKeep: d.FailureKeep, Adopted: d.Adopted, Tenants: make(map[string]netpolicy.LevelRecord, len(d.Tenants)+1)}
	for t, v := range d.Tenants {
		next.Tenants[t] = v
	}
	if change.Tenant == "" {
		if d.Global.Revision != expected {
			return d, ErrDNSUpstreamsRevision
		}
		if change.FailureKeep == "" && change.Change.Empty() {
			return d, &netpolicy.Error{Code: netpolicy.CodeInvalid, Reason: "empty change"}
		}
		if change.FailureKeep != "" {
			if !validFailureKeep(change.FailureKeep) {
				return d, &netpolicy.Error{Code: netpolicy.CodeInvalid, Entry: change.FailureKeep, Reason: "failure keep is 1h to 366d"}
			}
			next.FailureKeep = change.FailureKeep
		}
		if !change.Change.Empty() {
			rec, err := netpolicy.DNS.Apply(netpolicy.Cluster, d.Global, change.Change, nil)
			if err != nil {
				return d, err
			}
			next.Global = rec
		}
		next.Global.Revision = next.Revision
		return next, nil
	}
	if !validID(change.Tenant) || change.FailureKeep != "" {
		return d, &netpolicy.Error{Code: netpolicy.CodeInvalid, Entry: change.Tenant, Reason: "tenant record takes no failure keep"}
	}
	old := d.tenant(change.Tenant)
	if old.Revision != expected {
		return d, ErrDNSUpstreamsRevision
	}
	above := netpolicy.Denies(netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: d.Global})
	rec, err := netpolicy.DNS.Apply(netpolicy.Tenant, old, change.Change, above)
	if err != nil {
		return d, err
	}
	rec.Revision = next.Revision
	next.Tenants[change.Tenant] = rec
	return next, nil
}

// dnsUpstreamsTenantGone drops the records of tenants the new catalog no
// longer holds, inside the same catalog command (contract section 4).
func dnsUpstreamsTenantGone(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code) {
	d, _, err := p.dnsUpstreams(s)
	if err != nil {
		return nil, state.Invalid
	}
	changed := false
	for t := range d.Tenants {
		if _, ok := c.Tenant(t); !ok {
			delete(d.Tenants, t)
			changed = true
		}
	}
	for k := range d.Adopted {
		if t, ok := strings.CutPrefix(k, "tenant/"); ok {
			if _, exists := c.Tenant(t); !exists {
				d.Adopted = maps.Clone(d.Adopted)
				delete(d.Adopted, k)
				changed = true
			}
		}
	}
	if !changed {
		return nil, state.Applied
	}
	// The record set changes without a user change: the revision moves so
	// readers see it, and Last says so (no operator, no event).
	from := d.Revision
	d.Revision++
	return p.writeDNSUpstreams(s, d, DNSUpstreamsLast{TenantGone: true, From: from, To: d.Revision})
}

// dnsUpstreamsBook is the DNSUpstreamsKey Raft book (see book.go).
var dnsUpstreamsBook = Book{
	Key:        DNSUpstreamsKey,
	Actions:    []string{DNSUpstreamsAction, AdoptDNSUpstreamsAction},
	Reduce:     Policy.reduceDNSUpstreams,
	Authorize:  authorizeDNSUpstreams,
	Events:     rootEvents(dnsUpstreamsEvents),
	TenantGone: dnsUpstreamsTenantGone,
}

// authorizeDNSUpstreams: the cluster level is a cluster manager's, a tenant
// level a network manager's of that tenant (the same action that manages
// its networks' DNS).
func authorizeDNSUpstreams(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	var change DNSUpstreamsChange
	if op.Change.Action == AdoptDNSUpstreamsAction {
		scope, _, ok := adoptDNSUpstreamsPayload(op.Change.Payload)
		if !ok {
			return access.ErrDenied
		}
		change.Tenant = scope
	} else if canonical(op.Change.Payload, &change) != nil {
		return access.ErrDenied
	}
	if change.Tenant == "" {
		return authorizeCluster(p, s, c, op)
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, change.Tenant, access.ManageNetwork, "")
}

func dnsUpstreamsEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, _, err := p.dnsUpstreams(before)
	if err != nil {
		return err
	}
	next, last, err := p.dnsUpstreams(after)
	if err != nil || next.Revision == old.Revision || last.TenantGone {
		return err
	}
	change := dnsUpstreamsLastChange(last)
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, *last.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, dnsChangeSummary(change)
	if change.Tenant == "" {
		emit("dns-upstreams-changed", "cluster", eventlog.Target{}, detail)
	} else {
		emit("dns-upstreams-changed", "tenant", eventlog.Target{Tenant: change.Tenant}, detail)
	}
	return nil
}

func dnsChangeSummary(c DNSUpstreamsChange) string {
	var parts []string
	for _, l := range []struct {
		name string
		d    *netpolicy.ListDelta
	}{{"", c.Change.Allow}, {"deny", c.Change.Deny}} {
		if l.d == nil {
			continue
		}
		for _, v := range l.d.Remove {
			parts = append(parts, l.name+"-"+v)
		}
		for _, v := range l.d.Add {
			parts = append(parts, l.name+"+"+v)
		}
		if len(l.d.Order) != 0 {
			parts = append(parts, "order")
		}
	}
	if c.FailureKeep != "" {
		parts = append(parts, "failure-keep "+c.FailureKeep)
	}
	return strings.Join(parts, " ")
}

// DNSUpstreamsEffective is the joined list for one query source, still
// holding the cluster's Server entry; Resolve expands it on one server.
type DNSUpstreamsEffective struct {
	netpolicy.Effective
}

// Resolve is the addresses to ask, in order, on a server whose own
// resolvers are host (netpolicy.HostResolvers of its resolv.conf).
func (e DNSUpstreamsEffective) Resolve(host []netip.AddrPort) []netip.AddrPort {
	x := e.ExpandServer(host)
	out := make([]netip.AddrPort, 0, len(x.Entries))
	for _, s := range x.Entries {
		out = append(out, s.Entry.AddrPort())
	}
	return out
}

// EffectiveDNSUpstreams is the joined list for a query from scope
// (contract section 5): Tenant "" is the cluster level alone (cluster
// apps, the system network); Network "" skips the network level (a lookup
// not made on one network, such as egress domains); App "" skips the app
// level. It reads committed state only.
func (p Policy) EffectiveDNSUpstreams(s state.State, scope netpolicy.Scope) (DNSUpstreamsEffective, error) {
	layers, err := p.dnsLayers(s, scope)
	if err != nil {
		return DNSUpstreamsEffective{}, err
	}
	return DNSUpstreamsEffective{netpolicy.Combine(netpolicy.Ordered, layers...)}, nil
}

func (p Policy) dnsLayers(s state.State, scope netpolicy.Scope) ([]netpolicy.Layer, error) {
	if scope.Tenant == "" && (scope.Network != "" || scope.App != "") {
		return nil, ErrCatalog
	}
	d, err := p.DNSUpstreams(s)
	if err != nil {
		return nil, err
	}
	layers := []netpolicy.Layer{{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: d.Global}}
	if scope.Tenant == "" {
		return layers, nil
	}
	layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: scope.Tenant}, Record: d.tenant(scope.Tenant)})
	// The network level: a managed network that chose its own list
	// replaces what the levels above allow (Jay 23:29 KST).
	if scope.Network != "" {
		own, ok, err := p.networkOwnUpstreams(s, scope.Tenant, scope.Network)
		if err != nil {
			return nil, err
		}
		if ok {
			layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Network, Tenant: scope.Tenant, Network: scope.Network}, Record: own, Replace: true})
		}
	}
	if scope.App != "" {
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return nil, err
		}
		layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.App, Tenant: scope.Tenant, App: scope.App}, Record: appDNSUpstreams(apps, scope.Tenant, scope.App)})
	}
	return layers, nil
}

// appDNSUpstreams is the app's x-sfc.dns from its current document, or
// nothing when it has none or no document.
func appDNSUpstreams(apps Apps, tenant, app string) netpolicy.LevelRecord {
	c, ok := appDocument(apps, tenant, app)
	if !ok {
		return netpolicy.LevelRecord{}
	}
	return c.DNSUpstreams()
}

// serviceDNSUpstreams is a service's compose dns: as its upstream additions.
func serviceDNSUpstreams(apps Apps, tenant, app, service string) netpolicy.LevelRecord {
	c, ok := appDocument(apps, tenant, app)
	if !ok {
		return netpolicy.LevelRecord{}
	}
	return c.ServiceDNSUpstreams(service)
}

// appDocument is the running app's own document, parsed.
func appDocument(apps Apps, tenant, app string) (deployment.Compose, bool) {
	e, ok := apps.lookup(appKey(tenant, app))
	if !ok {
		return deployment.Compose{}, false
	}
	x, ok := e.Inventory.Execution()
	if !ok {
		return deployment.Compose{}, false
	}
	doc := x.Blueprint().OriginalDocument()
	if doc == nil {
		return deployment.Compose{}, false
	}
	parse := deployment.ParseCompose
	if e.Standalone != nil {
		parse = deployment.ParseStandalone
	}
	c, err := parse(doc.Body)
	if err != nil {
		return deployment.Compose{}, false
	}
	return c, true
}

// DNSUpstreamsQuery reads one level: Tenant "" the cluster; App set, that
// app of Tenant (read only, it changes through app.yaml).
type DNSUpstreamsQuery struct {
	Tenant, App string `json:",omitempty"`
}

// DNSSourced is one entry and the level it came from.
type DNSSourced struct {
	Entry string
	From  netpolicy.Origin
}

// DNSRemoved is an entry a deny took out of the effective list.
type DNSRemoved struct {
	Entry          string
	From, DeniedBy netpolicy.Origin
	Deny           string
}

// DNSInherited is what the levels above give: their joined list (after
// their denies) and their deny entries.
type DNSInherited struct {
	Allow, Deny []DNSSourced
}

// DNSUpstreamsView is one level (contract section 5): its own record, what
// it inherits, the effective list (Server still unexpanded: each server
// puts its own resolvers there) and what denies took out.
type DNSUpstreamsView struct {
	Schema uint8
	// Revision is the record's revision, the Expected of a change; 0 for
	// an app and for a tenant never changed.
	Revision    uint64
	BookRoot    uint64
	Own         netpolicy.LevelRecord
	Inherited   DNSInherited
	Effective   []DNSSourced
	Removed     []DNSRemoved `json:",omitempty"`
	FailureKeep string       `json:",omitempty"` // cluster only
	Editable    bool
}

func (v DNSUpstreamsView) Valid() bool { return v.Schema == 1 }

// ReadDNSUpstreams is one level for session: the cluster for any signed-in
// account (every lower level shows it), a tenant or app for a tenant reader.
func (p Policy) ReadDNSUpstreams(s state.State, session access.Session, at int64, q DNSUpstreamsQuery) (DNSUpstreamsView, error) {
	current, err := p.Current(s)
	if err != nil {
		return DNSUpstreamsView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return DNSUpstreamsView{}, err
	}
	issuer := current.Issuer(session.Issuer)
	if q.Tenant == "" && q.App != "" || q.Tenant != "" && !validID(q.Tenant) || q.App != "" && !validID(q.App) {
		return DNSUpstreamsView{}, ErrCatalog
	}
	if q.Tenant == "" {
		if c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.Read, "") != nil && c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") != nil {
			return DNSUpstreamsView{}, access.ErrDenied
		}
	} else if _, ok := c.Tenant(q.Tenant); !ok || c.AuthorizeSession(session, p.Cluster, issuer, at, q.Tenant, access.Read, "") != nil {
		return DNSUpstreamsView{}, access.ErrDenied
	}
	layers, err := current.dnsLayers(s, netpolicy.Scope{Tenant: q.Tenant, App: q.App})
	if err != nil {
		return DNSUpstreamsView{}, err
	}
	d, err := current.DNSUpstreams(s)
	if err != nil {
		return DNSUpstreamsView{}, err
	}
	own := layers[len(layers)-1]
	v := DNSUpstreamsView{Schema: 1, BookRoot: d.Revision, Own: own.Record}
	v.Own.Revision = 0
	switch {
	case q.Tenant == "":
		v.Revision, v.FailureKeep = d.Global.Revision, d.FailureKeep
		v.Editable = c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil
	case q.App == "":
		v.Revision = d.tenant(q.Tenant).Revision
		v.Editable = c.AuthorizeSession(session, p.Cluster, issuer, at, q.Tenant, access.ManageNetwork, "") == nil
	}
	above := layers[:len(layers)-1]
	v.Inherited.Allow = dnsSourced(netpolicy.Combine(netpolicy.Ordered, above...).Entries)
	for _, d := range netpolicy.Denies(above...) {
		v.Inherited.Deny = append(v.Inherited.Deny, DNSSourced{Entry: d.Entry.String(), From: d.From})
	}
	eff := netpolicy.Combine(netpolicy.Ordered, layers...)
	v.Effective = dnsSourced(eff.Entries)
	for _, r := range eff.Removed {
		v.Removed = append(v.Removed, DNSRemoved{Entry: r.Entry.String(), From: r.From, DeniedBy: r.DeniedBy, Deny: r.Deny.String()})
	}
	return v, nil
}

func dnsSourced(list []netpolicy.Sourced) []DNSSourced {
	out := make([]DNSSourced, 0, len(list))
	for _, e := range list {
		out = append(out, DNSSourced{Entry: e.Entry.String(), From: e.From})
	}
	return out
}

// DNSDenyImpact is what a new deny entry at the cluster (tenant "") or at
// tenant would take out of effective lists; the confirmation before such a
// change shows it.
func (p Policy) DNSDenyImpact(s state.State, tenant, entry string) (DNSDenyImpactReply, error) {
	level := netpolicy.Cluster
	if tenant != "" {
		level = netpolicy.Tenant
	}
	deny, err := netpolicy.DNS.Parse(level, netpolicy.Deny, entry)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	d, err := p.DNSUpstreams(s)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	a, err := p.readOnlyApps(s)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	// hit reports whether the deny takes an entry out, and emptied whether
	// it takes out every remaining one.
	hit := func(layers []netpolicy.Layer) (hit, emptied bool) {
		entries := netpolicy.Combine(netpolicy.Ordered, layers...).Entries
		left := 0
		for _, e := range entries {
			if deny.Covers(e.Entry) {
				hit = true
			} else {
				left++
			}
		}
		return hit, hit && left == 0
	}
	c, err := p.Catalog(s)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	v := DNSDenyImpactReply{ByTenant: []DNSDenyTenantImpact{}, Emptied: []DNSAppRef{}}
	cluster := netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: d.Global}
	byTenant := map[string]*DNSDenyTenantImpact{}
	for _, t := range c.Tenants() {
		if tenant != "" && t.ID != tenant {
			continue
		}
		impact := DNSDenyTenantImpact{Tenant: t.ID, AppNames: []string{}}
		hitTenant, _ := hit([]netpolicy.Layer{cluster, {From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: t.ID}, Record: d.tenant(t.ID)}})
		for key := range s.RangeObjects(services.ManagedDNSPrefix + t.ID + "/") {
			network := strings.TrimPrefix(key, services.ManagedDNSPrefix+t.ID+"/")
			own, ok, err := p.networkOwnUpstreams(s, t.ID, network)
			if err != nil {
				return DNSDenyImpactReply{}, err
			}
			if ok {
				if h, _ := hit([]netpolicy.Layer{cluster, {From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: t.ID}, Record: d.tenant(t.ID)}, {From: netpolicy.Origin{Level: netpolicy.Network, Tenant: t.ID, Network: network}, Record: own, Replace: true}}); h {
					impact.Networks++
				}
			}
		}
		if hitTenant {
			v.Tenants++
		}
		v.ByTenant = append(v.ByTenant, impact)
		byTenant[t.ID] = &v.ByTenant[len(v.ByTenant)-1]
	}
	keys := make([]string, 0, a.count())
	for key := range a.each() {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		t, app, ok := strings.Cut(key, "/")
		impact := byTenant[t]
		if !ok || impact == nil {
			continue
		}
		layers := []netpolicy.Layer{cluster, {From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: t}, Record: d.tenant(t)}}
		h, emptied := hit(append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.App, Tenant: t, App: app}, Record: appDNSUpstreams(a, t, app)}))
		if h {
			v.Apps++
			impact.Apps++
			impact.AppNames = append(impact.AppNames, app)
		}
		if emptied {
			v.Emptied = append(v.Emptied, DNSAppRef{Tenant: t, App: app})
		}
	}
	// A cluster answer lists only the tenants it touches.
	if tenant == "" {
		v.ByTenant = slices.DeleteFunc(v.ByTenant, func(t DNSDenyTenantImpact) bool { return t.Apps == 0 && t.Networks == 0 })
	}
	return v, nil
}

// DNSDenyImpactQuery asks what a new deny entry at the cluster (Tenant "")
// or a tenant level would drop.
type DNSDenyImpactQuery struct {
	Tenant string `json:",omitempty"`
	Entry  string
}

// DNSDenyImpactReply counts the tenants and apps that would lose an address;
// ByTenant breaks it down per tenant (a tenant query has exactly its own)
// and Emptied lists the apps left with no upstream at all.
type DNSDenyImpactReply struct {
	Tenants, Apps int
	ByTenant      []DNSDenyTenantImpact
	Emptied       []DNSAppRef
}

// DNSDenyTenantImpact is one tenant's share: apps and networks with their
// own list that would lose an address.
type DNSDenyTenantImpact struct {
	Tenant         string
	Apps, Networks int
	AppNames       []string
}

// DNSAppRef names one app.
type DNSAppRef struct {
	Tenant, App string
}

// ReadDNSDenyImpact is DNSDenyImpact for whoever may change that level.
func (p Policy) ReadDNSDenyImpact(s state.State, session access.Session, at int64, q DNSDenyImpactQuery) (DNSDenyImpactReply, error) {
	current, err := p.Current(s)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return DNSDenyImpactReply{}, err
	}
	action := access.ManageCluster
	if q.Tenant != "" {
		if _, ok := c.Tenant(q.Tenant); !ok {
			return DNSDenyImpactReply{}, access.ErrDenied
		}
		action = access.ManageNetwork
	}
	if c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, q.Tenant, action, "") != nil {
		return DNSDenyImpactReply{}, access.ErrDenied
	}
	return current.DNSDenyImpact(s, q.Tenant, q.Entry)
}

// AuthorizeDNSObservation admits a read of the nodes' upstream DNS status
// and failure records: tenant "" (every source, cluster apps included) for a
// cluster reader or manager, else that tenant's Read
// (devel/design/upstream-dns-levels.md, 상태와 실패 기록).
func (p Policy) AuthorizeDNSObservation(s state.State, session access.Session, at int64, tenant string) error {
	current, err := p.Current(s)
	if err != nil {
		return err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return err
	}
	issuer := current.Issuer(session.Issuer)
	if tenant == "" {
		if c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.Read, "") != nil && c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") != nil {
			return access.ErrDenied
		}
		return nil
	}
	if !validID(tenant) {
		return ErrCatalog
	}
	if _, ok := c.Tenant(tenant); !ok || c.AuthorizeSession(session, p.Cluster, issuer, at, tenant, access.Read, "") != nil {
		return access.ErrDenied
	}
	return nil
}
