// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Upstream DNS levels ("바깥 이름 물어볼 DNS", devel/design/upstream-dns-levels.md
// and the common contract devel/proposals/netpolicy-common.md): the cluster
// and each tenant keep a record in Raft, an app its app.yaml x-sfc.dns. A
// change is the signed configure-dns-upstreams with the record's revision
// and a delta, never a whole list. The web decides no permission: editable
// is sfcd's.

type dnsOriginView struct {
	Level   string `json:"level"`
	Tenant  string `json:"tenant,omitempty"`
	Network string `json:"network,omitempty"`
	App     string `json:"app,omitempty"`
}

func newDNSOrigin(o netpolicy.Origin) dnsOriginView {
	return dnsOriginView{Level: o.Level.String(), Tenant: o.Tenant, Network: o.Network, App: o.App}
}

type dnsSourcedView struct {
	Entry string        `json:"entry"`
	From  dnsOriginView `json:"from"`
}

type dnsRemovedView struct {
	Entry    string        `json:"entry"`
	From     dnsOriginView `json:"from"`
	DeniedBy dnsOriginView `json:"deniedBy"`
	Deny     string        `json:"deny"`
}

type dnsUpstreamsView struct {
	Revision uint64 `json:"revision"`
	Own      struct {
		Upstreams []string `json:"upstreams"`
		Deny      []string `json:"deny"`
	} `json:"own"`
	Inherited struct {
		Upstreams []dnsSourcedView `json:"upstreams"`
		Deny      []dnsSourcedView `json:"deny"`
	} `json:"inherited"`
	Effective   []dnsSourcedView `json:"effective"`
	Removed     []dnsRemovedView `json:"removed"`
	FailureKeep string           `json:"failureKeep,omitempty"`
	Editable    bool             `json:"editable"`
	Limits      struct {
		Upstreams int `json:"upstreams"`
		Deny      int `json:"deny"`
	} `json:"limits"`
}

func sourcedViews(in []control.DNSSourced) []dnsSourcedView {
	out := make([]dnsSourcedView, 0, len(in))
	for _, e := range in {
		out = append(out, dnsSourcedView{Entry: e.Entry, From: newDNSOrigin(e.From)})
	}
	return out
}

func newDNSUpstreamsView(v control.DNSUpstreamsView) dnsUpstreamsView {
	var out dnsUpstreamsView
	out.Revision, out.FailureKeep, out.Editable = v.Revision, v.FailureKeep, v.Editable
	out.Own.Upstreams = append([]string{}, v.Own.Allow...)
	out.Own.Deny = append([]string{}, v.Own.Deny...)
	out.Inherited.Upstreams = sourcedViews(v.Inherited.Allow)
	out.Inherited.Deny = sourcedViews(v.Inherited.Deny)
	out.Effective = sourcedViews(v.Effective)
	out.Removed = []dnsRemovedView{}
	for _, r := range v.Removed {
		out.Removed = append(out.Removed, dnsRemovedView{Entry: r.Entry, From: newDNSOrigin(r.From), DeniedBy: newDNSOrigin(r.DeniedBy), Deny: r.Deny})
	}
	out.Limits.Upstreams, out.Limits.Deny = netpolicy.DNS.AllowLimit, netpolicy.DNS.DenyLimit
	return out
}

func (s *Server) readDNSUpstreams(w http.ResponseWriter, r *http.Request, ws *webSession, q control.DNSUpstreamsQuery) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (dnsUpstreamsView, error) {
		v, err := c.DNSUpstreams(ctx, q)
		if err != nil {
			return dnsUpstreamsView{}, err
		}
		return newDNSUpstreamsView(v), nil
	})
}

// GET /cluster/dns-upstreams → dns-upstreams (cluster).
func (s *Server) handleClusterDNSUpstreams(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readDNSUpstreams(w, r, ws, control.DNSUpstreamsQuery{})
}

// GET /t/{t}/dns-upstreams → dns-upstreams (tenant).
func (s *Server) handleTenantDNSUpstreams(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readDNSUpstreams(w, r, ws, control.DNSUpstreamsQuery{Tenant: r.PathValue("t")})
}

// GET /t/{t}/apps/{app}/dns-upstreams → dns-upstreams (app, read only).
func (s *Server) handleAppDNSUpstreams(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readDNSUpstreams(w, r, ws, control.DNSUpstreamsQuery{Tenant: r.PathValue("t"), App: r.PathValue("app")})
}

type dnsDeltaView struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
	Order  []string `json:"order,omitempty"`
}

func (d *dnsDeltaView) delta() *netpolicy.ListDelta {
	if d == nil {
		return nil
	}
	return &netpolicy.ListDelta{Add: d.Add, Remove: d.Remove, Order: d.Order}
}

// dnsChangeError is the contract's refusal code as the HTTP error code
// (INVALID_ENTRY, ENTRY_DENIED, PRIVATE_ENTRY, RESERVED_ENTRY, ENTRY_LIMIT)
// or conflict for a stale revision.
func dnsChangeError(err error) error {
	var e *netpolicy.Error
	switch {
	case errors.As(err, &e):
		return &httpErr{http.StatusUnprocessableEntity, e.Code, e.Error()}
	case errors.Is(err, control.ErrDNSUpstreamsRevision):
		return &httpErr{http.StatusConflict, "conflict", "the setting changed since it was read"}
	}
	return err
}

func (s *Server) changeDNSUpstreams(w http.ResponseWriter, r *http.Request, ws *webSession, tenant string) {
	var req struct {
		OpID        string        `json:"opId"`
		Revision    uint64        `json:"revision"`
		Upstreams   *dnsDeltaView `json:"upstreams,omitempty"`
		Deny        *dnsDeltaView `json:"deny,omitempty"`
		FailureKeep string        `json:"failureKeep,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		change := control.DNSUpstreamsChange{Tenant: tenant, Change: netpolicy.Change{Allow: req.Upstreams.delta(), Deny: req.Deny.delta()}, FailureKeep: req.FailureKeep}
		if tenant != "" && req.FailureKeep != "" {
			return "", nil, 0, "", invalid("failureKeep is a cluster setting")
		}
		// Check the change against the current record first, so a mistake
		// is a clear refusal instead of a rejected signed change.
		v, err := c.DNSUpstreams(ctx, control.DNSUpstreamsQuery{Tenant: tenant})
		if err != nil {
			return "", nil, 0, "", err
		}
		if v.Revision != req.Revision {
			return "", nil, 0, "", dnsChangeError(control.ErrDNSUpstreamsRevision)
		}
		var current control.DNSUpstreams
		own := v.Own
		own.Revision = v.Revision
		current.Revision, current.FailureKeep = v.BookRoot, v.FailureKeep
		if tenant == "" {
			current.Global = own
		} else {
			current.Tenants = map[string]netpolicy.LevelRecord{tenant: own}
			for _, d := range v.Inherited.Deny {
				if d.From.Level == netpolicy.Cluster {
					current.Global.Deny = append(current.Global.Deny, d.Entry)
				}
			}
		}
		if current.FailureKeep == "" {
			current.FailureKeep = control.DefaultDNSFailureKeep
		}
		if _, err := current.Apply(change, req.Revision); err != nil {
			return "", nil, 0, "", dnsChangeError(err)
		}
		target := "cluster-dns-upstreams"
		if tenant != "" {
			target = "dns-upstreams"
		}
		return sfc.ActionConfigureDNSUpstreams, change, req.Revision, target, nil
	})
}

// PATCH /cluster/dns-upstreams {opId, revision, upstreams?:{add, remove,
// order}, deny?:{add, remove}, failureKeep?} → configure-dns-upstreams.
func (s *Server) handleClusterDNSUpstreamsChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.changeDNSUpstreams(w, r, ws, "")
}

// PATCH /t/{t}/dns-upstreams {opId, revision, upstreams?, deny?} →
// configure-dns-upstreams for the tenant record.
func (s *Server) handleTenantDNSUpstreamsChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.changeDNSUpstreams(w, r, ws, r.PathValue("t"))
}

// dnsDenyImpactView: a cluster answer has tenants, apps, byTenant (only
// touched tenants) and emptied; a tenant answer has apps, appNames,
// networks and emptied.
type dnsDenyImpactView struct {
	Tenants  *int                      `json:"tenants,omitempty"`
	Apps     int                       `json:"apps"`
	AppNames []string                  `json:"appNames,omitempty"`
	Networks *int                      `json:"networks,omitempty"`
	ByTenant []dnsDenyTenantImpactView `json:"byTenant,omitempty"`
	Emptied  []dnsAppRefView           `json:"emptied"`
}

type dnsDenyTenantImpactView struct {
	Tenant   string `json:"tenant"`
	Apps     int    `json:"apps"`
	Networks int    `json:"networks"`
}

type dnsAppRefView struct {
	Tenant string `json:"tenant"`
	App    string `json:"app"`
}

func newDNSDenyImpactView(v control.DNSDenyImpactReply, tenant string) dnsDenyImpactView {
	out := dnsDenyImpactView{Apps: v.Apps, Emptied: []dnsAppRefView{}}
	for _, e := range v.Emptied {
		out.Emptied = append(out.Emptied, dnsAppRefView{Tenant: e.Tenant, App: e.App})
	}
	if tenant != "" {
		out.AppNames, out.Networks = []string{}, new(int)
		for _, t := range v.ByTenant {
			if t.Tenant == tenant {
				out.AppNames = append(out.AppNames, t.AppNames...)
				*out.Networks = t.Networks
			}
		}
		return out
	}
	out.Tenants, out.ByTenant = &v.Tenants, []dnsDenyTenantImpactView{}
	for _, t := range v.ByTenant {
		out.ByTenant = append(out.ByTenant, dnsDenyTenantImpactView{Tenant: t.Tenant, Apps: t.Apps, Networks: t.Networks})
	}
	return out
}

func (s *Server) dnsDenyImpact(w http.ResponseWriter, r *http.Request, ws *webSession, tenant string) {
	var req struct {
		Entry string `json:"entry"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (dnsDenyImpactView, error) {
		v, err := c.DNSDenyImpact(ctx, control.DNSDenyImpactQuery{Tenant: tenant, Entry: req.Entry})
		return newDNSDenyImpactView(v, tenant), err
	})
}

// POST /cluster/dns-upstreams/deny-impact {entry} → {tenants, apps,
// byTenant:[{tenant, apps, networks}], emptied:[{tenant, app}]}.
func (s *Server) handleClusterDNSDenyImpact(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.dnsDenyImpact(w, r, ws, "")
}

// POST /t/{t}/dns-upstreams/deny-impact {entry} → {apps, appNames,
// networks, emptied:[{tenant, app}]}.
func (s *Server) handleTenantDNSDenyImpact(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.dnsDenyImpact(w, r, ws, r.PathValue("t"))
}
