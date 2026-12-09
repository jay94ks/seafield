// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
)

// IngressHealth reads or acts on the backends one node's ingress holds
// down (Jay 2026-12-01 18:12–18:25 KST: checks are triggered; a down
// backend answers 503 until its recheck). Like a slot hold it never goes
// through Raft: the node checks the session against its own committed
// state, so it works without a quorum.
type IngressHealth struct {
	Node string
	// Action is list (the down backends the session may see) or check
	// (cancel their schedules and check them at once: the web's top-bar
	// button, sfcli).
	Action string
}

// Valid checks the shape.
func (h IngressHealth) Valid() bool {
	return validID(h.Node) && (h.Action == "list" || h.Action == "check")
}

// IngressHealthResult is the node's answer. Down are the backends the
// session may see that are down now (after a check: still down, the check
// itself runs at the next round); Checked counts the targets rescheduled.
// Code is "" or INGRESS_HEALTH_UNAVAILABLE.
type IngressHealthResult struct {
	Schema  uint8
	Node    string
	Action  string
	Code    string                `json:",omitempty"`
	Down    []ingress.BackendDown `json:",omitempty"`
	Checked int                   `json:",omitempty"`
}

// Valid checks the shape.
func (r IngressHealthResult) Valid() bool {
	return r.Schema == 1 && validID(r.Node) && (r.Action == "list" || r.Action == "check") && len(r.Down) <= 65536 && r.Checked >= 0
}

// IngressHealthAccess answers, for one session, whether it may see an
// instance's down backends (a cluster manager, or the tenant's readers)
// and check them (a cluster manager, or the tenant's route managers).
// An instance with no tenant (a cluster app) takes a cluster manager.
func (p Policy) IngressHealthAccess(s state.State, session access.Session, at int64) (see, check func(tenant string) bool, err error) {
	current, err := p.Current(s)
	if err != nil {
		return nil, nil, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return nil, nil, err
	}
	issuer := current.Issuer(session.Issuer)
	admin := c.AuthorizeSession(session, current.Cluster, issuer, at, "", access.ManageCluster, "") == nil
	see = func(tenant string) bool {
		return admin || tenant != "" && c.AuthorizeSession(session, current.Cluster, issuer, at, tenant, access.Read, "") == nil
	}
	check = func(tenant string) bool {
		return admin || tenant != "" && c.AuthorizeSession(session, current.Cluster, issuer, at, tenant, access.ManageRoutes, "") == nil
	}
	return see, check, nil
}
