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

// Outbound connection lists ("바깥 연결 허용", devel/proposals/app-egress.md
// and the common contract devel/proposals/netpolicy-common.md): the cluster
// and each tenant keep a record in Raft, an app its app.yaml x-sfc.egress.
// An app may reach what any level allows and nothing any level denies. A
// change is the signed configure-egress with the record's revision and a
// delta, never a whole list. The web decides no permission: editable is
// sfcd's. The lists have no count limit (Jay 23:22 KST), so the view has
// no limits.

type egressView struct {
	Revision uint64 `json:"revision"`
	Own      struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"own"`
	Inherited struct {
		Allow []dnsSourcedView `json:"allow"`
		Deny  []dnsSourcedView `json:"deny"`
	} `json:"inherited"`
	Effective []dnsSourcedView `json:"effective"`
	Removed   []dnsRemovedView `json:"removed"`
	Editable  bool             `json:"editable"`
	// Automatic: a cluster app with no list of its own, so every public
	// address is open (private and cluster ranges never).
	Automatic bool `json:"automatic"`
}

func policySourced(in []netpolicy.Sourced) []dnsSourcedView {
	out := make([]dnsSourcedView, 0, len(in))
	for _, e := range in {
		out = append(out, dnsSourcedView{Entry: e.Entry.String(), From: newDNSOrigin(e.From)})
	}
	return out
}

func newEgressView(v control.EgressView) egressView {
	var out egressView
	out.Revision, out.Editable, out.Automatic = v.Revision, v.Editable, v.Automatic
	out.Own.Allow = append([]string{}, v.Own.Allow...)
	out.Own.Deny = append([]string{}, v.Own.Deny...)
	out.Inherited.Allow = policySourced(v.Inherited.Allow)
	out.Inherited.Deny = policySourced(v.Inherited.Deny)
	out.Effective = policySourced(v.Effective)
	out.Removed = []dnsRemovedView{}
	for _, r := range v.Removed {
		out.Removed = append(out.Removed, dnsRemovedView{Entry: r.Entry.String(), From: newDNSOrigin(r.From), DeniedBy: newDNSOrigin(r.DeniedBy), Deny: r.Deny.String()})
	}
	return out
}

func (s *Server) readEgress(w http.ResponseWriter, r *http.Request, ws *webSession, scope netpolicy.Scope) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (egressView, error) {
		v, err := c.Egress(ctx, control.EgressQuery{Scope: scope})
		if err != nil {
			return egressView{}, err
		}
		return newEgressView(v), nil
	})
}

// GET /cluster/egress → egress (cluster record).
func (s *Server) handleClusterEgress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readEgress(w, r, ws, netpolicy.Scope{})
}

// GET /t/{t}/egress → egress (tenant record).
func (s *Server) handleTenantEgress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readEgress(w, r, ws, netpolicy.Scope{Tenant: r.PathValue("t")})
}

// GET /t/{t}/apps/{app}/egress → egress (the app's view: own is its
// app.yaml x-sfc.egress, revision 0, no deny, never editable here).
func (s *Server) handleAppEgress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readEgress(w, r, ws, netpolicy.Scope{Tenant: r.PathValue("t"), App: r.PathValue("app")})
}

// GET /cluster-apps/{app}/egress → egress (a cluster app's own list: single
// public addresses and domains, no deny; the cluster deny applies, the
// cluster allow does not; automatic while it has none).
func (s *Server) handleClusterAppEgress(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.readEgress(w, r, ws, netpolicy.Scope{App: r.PathValue("app")})
}

type egressDeltaView struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

func (d *egressDeltaView) delta() *netpolicy.ListDelta {
	if d == nil {
		return nil
	}
	return &netpolicy.ListDelta{Add: d.Add, Remove: d.Remove}
}

// errEgressRevision: the record moved since the screen read it.
var errEgressRevision = errors.New("egress record changed")

func egressChangeError(err error) error {
	var e *netpolicy.Error
	switch {
	case errors.Is(err, errEgressRevision):
		return &httpErr{http.StatusConflict, "conflict", "the setting changed since it was read"}
	case errors.As(err, &e) && e.Code == control.CodeConflict:
		return &httpErr{http.StatusConflict, "conflict", "the setting changed since it was read"}
	case errors.As(err, &e):
		return &httpErr{http.StatusUnprocessableEntity, e.Code, e.Error()}
	}
	return err
}

func (s *Server) changeEgress(w http.ResponseWriter, r *http.Request, ws *webSession, scope netpolicy.Scope) {
	var req struct {
		OpID     string           `json:"opId"`
		Revision uint64           `json:"revision"`
		Allow    *egressDeltaView `json:"allow,omitempty"`
		Deny     *egressDeltaView `json:"deny,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		tenant, clusterApp := scope.Tenant, scope.Tenant == "" && scope.App != ""
		change := control.EgressChange{Scope: scope, Change: netpolicy.Change{Allow: req.Allow.delta(), Deny: req.Deny.delta()}}
		if change.Allow == nil && change.Deny == nil {
			return "", nil, 0, "", invalid("allow or deny: nothing to change")
		}
		if clusterApp && change.Deny != nil {
			return "", nil, 0, "", invalid("deny: a cluster app has no deny list (the cluster's applies)")
		}
		// Check the change against the current record first, so a mistake
		// is a clear refusal instead of a rejected signed change. sfcd
		// still judges it (tenant network ranges, the committed record).
		v, err := c.Egress(ctx, control.EgressQuery{Scope: change.Scope})
		if err != nil {
			return "", nil, 0, "", err
		}
		if v.Revision != req.Revision {
			return "", nil, 0, "", egressChangeError(errEgressRevision)
		}
		level := netpolicy.Cluster
		switch {
		case clusterApp:
			level = netpolicy.App
		case tenant != "":
			level = netpolicy.Tenant
		}
		var above netpolicy.DenySet
		if tenant != "" || clusterApp {
			var deny []string
			for _, d := range v.Inherited.Deny {
				deny = append(deny, d.Entry.String())
			}
			rec, err := netpolicy.Egress.Normalize(netpolicy.Cluster, nil, deny)
			if err == nil {
				above = netpolicy.Denies(netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: rec})
			}
		}
		if _, err := netpolicy.Egress.Apply(level, v.Own, change.Change, above); err != nil {
			return "", nil, 0, "", egressChangeError(err)
		}
		target := "cluster-egress"
		switch {
		case clusterApp:
			target = "cluster-app-egress/" + scope.App
		case tenant != "":
			target = "egress"
		}
		return sfc.ActionConfigureEgress, change, req.Revision, target, nil
	})
}

// PATCH /cluster/egress {opId, revision, allow?:{add, remove}, deny?:{add,
// remove}} → configure-egress (cluster record).
func (s *Server) handleClusterEgressChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.changeEgress(w, r, ws, netpolicy.Scope{})
}

// PATCH /t/{t}/egress {opId, revision, allow?, deny?} → configure-egress
// (tenant record).
func (s *Server) handleTenantEgressChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.changeEgress(w, r, ws, netpolicy.Scope{Tenant: r.PathValue("t")})
}

// PATCH /cluster-apps/{app}/egress {opId, revision, allow:{add, remove}} →
// configure-egress (the cluster app's record, ManageCluster). The first
// entry ends automatic; removing the last opens every public address again.
func (s *Server) handleClusterAppEgressChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.changeEgress(w, r, ws, netpolicy.Scope{App: r.PathValue("app")})
}
