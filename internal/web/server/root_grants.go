// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// rootGrantView is one node and the tenants granted root containers there
// (devel/design/root-containers.md). A node runs one only if its own
// node.yaml containers.root lists the tenant too.
type rootGrantView struct {
	Node    string   `json:"node"`
	Tenants []string `json:"tenants"`
}

type rootGrantsView struct {
	Revision uint64          `json:"revision"`
	Grants   []rootGrantView `json:"grants"`
}

// GET /cluster/root-grants → root-grants: every grant for a system
// administrator, else the session's own tenants'.
func (s *Server) handleRootGrants(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (rootGrantsView, error) {
		v, err := c.RootGrants(ctx)
		out := rootGrantsView{Revision: v.Book.Revision, Grants: []rootGrantView{}}
		for _, g := range v.Book.Grants {
			out.Grants = append(out.Grants, rootGrantView{Node: g.Node, Tenants: slices.Clone(g.Tenants)})
		}
		return out, err
	})
}

// PATCH /cluster/root-grants {opId, revision, grant?, revoke?} →
// set-root-grant. grant and revoke are {node, tenants}; a pair already
// granted (or not granted) is refused, as in sfcli node root.
func (s *Server) handleRootGrantsChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string          `json:"opId"`
		Revision uint64          `json:"revision"`
		Grant    []rootGrantView `json:"grant,omitempty"`
		Revoke   []rootGrantView `json:"revoke,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		pairs := func(in []rootGrantView) []control.RootGrant {
			var out []control.RootGrant
			for _, g := range in {
				t := slices.Clone(g.Tenants)
				slices.Sort(t)
				out = append(out, control.RootGrant{Node: g.Node, Tenants: slices.Compact(t)})
			}
			return out
		}
		d := control.RootGrantDelta{Grant: pairs(req.Grant), Revoke: pairs(req.Revoke)}
		v, err := c.RootGrants(ctx)
		if err != nil {
			return "", nil, 0, "", err
		}
		if v.Book.Revision != req.Revision {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "conflict", "root grants changed since they were read; read them again"}
		}
		if _, err := v.Book.Apply(req.Revision, d); err != nil {
			return "", nil, 0, "", invalid("the change does not apply: a pair is already granted, not granted, or not a node and tenant name")
		}
		return sfc.ActionSetRootGrant, d, req.Revision, "root-grants", nil
	})
}
