// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// sfcd's approval kinds (cd-candidate, ingress-host, network-route,
// secret-group, virtual-bridge) come from its `approvals` method, read for
// the cluster level (system administrators) and each tenant the reader
// belongs to. A decision is the item's own Approve or Deny command, signed
// with the item's Revision as Expected; a secret-group item runs the
// Vault approve flow once for each Group instead.

type approvalGroup struct {
	Realm    string   `json:"realm"`
	Group    string   `json:"group"`
	Services []string `json:"services"`
}

// sfcdKinds: the sfcd kinds a kind filter keeps (every one when empty).
func sfcdKinds(kinds []string) ([]string, bool) {
	if len(kinds) == 0 {
		return nil, true
	}
	var out []string
	for _, k := range kinds {
		if slices.Contains(control.ApprovalKinds, k) && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out, len(out) > 0
}

// sfcdStates: the sfcd state words a state filter keeps ("all" is every
// one).
func sfcdStates(states []string) ([]string, bool) {
	if slices.Contains(states, "all") {
		return slices.Clone(control.ApprovalStates), true
	}
	var out []string
	for _, st := range states {
		if slices.Contains(control.ApprovalStates, st) && !slices.Contains(out, st) {
			out = append(out, st)
		}
	}
	return out, len(out) > 0
}

// sfcdApprovals reads every page of each scope ("" is the cluster level)
// and keeps one item per Key, at most limit of them. A scope the reader
// may not read gives none.
func sfcdApprovals(ctx context.Context, c sfc.Conn, scopes, kinds, states []string, limit int) ([]control.Approval, error) {
	seen := map[string]bool{}
	var out []control.Approval
	for _, scope := range scopes {
		for after := ""; ; {
			page, err := c.Approvals(ctx, api.ApprovalsQuery{Tenant: scope, Kinds: kinds, States: states, After: after})
			if errors.Is(err, sfc.ErrDenied) {
				break
			}
			if err != nil {
				return nil, err
			}
			for _, a := range page.Items {
				if !seen[a.Key()] && len(out) < limit {
					seen[a.Key()] = true
					out = append(out, a)
				}
			}
			if page.Next == "" || page.Next == after || len(out) >= limit {
				break
			}
			after = page.Next
		}
	}
	return out, nil
}

func sfcdApprovalItem(a control.Approval) approvalItem {
	it := approvalItem{Kind: a.Kind, ID: a.ID, Scope: approvalScope{Level: a.Scope.Level, Tenant: a.Scope.Tenant, App: a.Scope.App},
		Subject: a.Subject, Effect: a.Effect, RequestedBy: a.RequestedBy, RequestedAt: a.RequestedAt, ExpiresAt: a.ExpiresAt, State: a.State,
		Deciders: []approvalDecider{{Role: a.Deciders.Role, Tenant: a.Deciders.Tenant}}, Proof: a.Proof, CanDecide: a.CanDecide,
		Waiting: []approvalWaiting{}, Revision: a.Revision}
	if a.Decision != nil {
		it.Decision = &approvalDecision{By: a.Decision.By, At: a.Decision.At, Reason: a.Decision.Reason}
	}
	for _, w := range a.Waiting {
		it.Waiting = append(it.Waiting, approvalWaiting{Kind: w.Kind, Op: w.Op})
	}
	if a.Approve != nil {
		it.Approve = &approvalCommand{Action: a.Approve.Action, Payload: a.Approve.Payload}
	}
	if a.Deny != nil {
		it.Deny = &approvalCommand{Action: a.Deny.Action, Payload: a.Deny.Payload}
	}
	for _, g := range a.Groups {
		it.Groups = append(it.Groups, approvalGroup{Realm: g.Realm, Group: g.Group, Services: append([]string{}, g.Services...)})
	}
	return it
}

// approvalScopes: where to look for an sfcd item: the tenant its ID
// starts with first, then the cluster level for an administrator, then
// the reader's other tenants.
func approvalScopes(acc incidentAccess, id string) []string {
	var out []string
	if t, _, ok := strings.Cut(id, "/"); ok {
		if _, member := acc.roles[t]; member {
			out = append(out, t)
		}
	}
	if acc.admin {
		out = append(out, "")
	}
	tenants := make([]string, 0, len(acc.roles))
	for t := range acc.roles {
		tenants = append(tenants, t)
	}
	slices.Sort(tenants)
	for _, t := range tenants {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// findSfcdApproval is the reader's pending item kind/id, nil when none.
func findSfcdApproval(ctx context.Context, c sfc.Conn, acc incidentAccess, kind, id string) (*control.Approval, error) {
	for _, scope := range approvalScopes(acc, id) {
		items, err := sfcdApprovals(ctx, c, []string{scope}, []string{kind}, []string{control.ApprovalPending}, 1<<30)
		if err != nil {
			return nil, err
		}
		for i := range items {
			if items[i].ID == id {
				return &items[i], nil
			}
		}
	}
	return nil, nil
}

type approvalDecisionReq struct {
	OpID        string            `json:"opId,omitempty"`
	Expected    uint64            `json:"expected"`
	Reason      string            `json:"reason,omitempty"`
	ConfirmName string            `json:"confirmName,omitempty"`
	Passwords   map[string]string `json:"passwords,omitempty"`
}

// sfcdDecision decides an sfcd item: its Approve or Deny command, signed
// on the reader's session with the item's Revision as Expected. The opId
// of a change already made gives that op back without reading again.
func (s *Server) sfcdDecision(w http.ResponseWriter, r *http.Request, ws *webSession, approve bool, kind, id string, req approvalDecisionReq) {
	if kind == control.ApprovalSecretGroup {
		s.secretGroupDecision(w, r, ws, approve, id, req)
		return
	}
	body := map[string]any{"kind": kind, "id": id, "approve": approve, "expected": req.Expected}
	if old, err := s.opt.Store.GetOp(ws.user.ID, req.OpID); err == nil && uuidRE.MatchString(req.OpID) {
		r.SetPathValue("t", old.Tenant)
		s.sharedCreate(w, r, ws, req.OpID, body, func(context.Context, sfc.Conn, sfc.Session) (string, any, uint64, string, error) {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "op-id-reused", "this opId was used for another change"}
		})
		return
	}
	acc, err := s.incidentAccessOf(r, ws)
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	ctx, cancel := s.callCtx(r)
	var item *control.Approval
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		item, err = findSfcdApproval(ctx, c, acc, kind, id)
		return err
	})
	cancel()
	switch {
	case err != nil:
		s.writeBackendError(w, ws, err)
		return
	case item == nil:
		writeError(w, http.StatusNotFound, "not-found", "no such approval waiting")
		return
	case item.Revision != req.Expected:
		writeError(w, http.StatusConflict, "approval-changed", "the item changed; read it again")
		return
	}
	cmd := item.Deny
	if approve {
		cmd = item.Approve
	}
	if !item.CanDecide || cmd == nil {
		writeError(w, http.StatusForbidden, "forbidden", "you cannot decide this item")
		return
	}
	r.SetPathValue("t", item.Scope.Tenant)
	target := kind + "/" + id
	s.sharedCreate(w, r, ws, req.OpID, body, func(context.Context, sfc.Conn, sfc.Session) (string, any, uint64, string, error) {
		return cmd.Action, sfcdPayload{json.RawMessage(cmd.Payload)}, item.Revision, target, nil
	})
}

// secretGroupDecision approves a secret-group item: the CD Vault approve
// flow once for each Group with a password in passwords (keyed
// "realm/group"); the answer lists each Group's outcome in order and
// stops at the first that fails. It has no deny.
func (s *Server) secretGroupDecision(w http.ResponseWriter, r *http.Request, ws *webSession, approve bool, id string, req approvalDecisionReq) {
	defer clear(req.Passwords)
	if !approve {
		writeError(w, http.StatusUnprocessableEntity, "approval-no-deny", "a Secret Group approval has no deny; leave it waiting")
		return
	}
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		writeError(w, http.StatusNotFound, "not-found", "no such approval waiting")
		return
	}
	tenant, app, candidate := parts[0], parts[1], parts[2]
	if _, err := hex.DecodeString(candidate); err != nil {
		writeError(w, http.StatusNotFound, "not-found", "no such approval waiting")
		return
	}
	acc, err := s.incidentAccessOf(r, ws)
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	ctx, cancel := s.callCtx(r)
	var item *control.Approval
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		item, err = findSfcdApproval(ctx, c, acc, control.ApprovalSecretGroup, id)
		return err
	})
	cancel()
	switch {
	case err != nil:
		s.writeBackendError(w, ws, err)
		return
	case item == nil:
		writeError(w, http.StatusNotFound, "not-found", "no such approval waiting")
		return
	case item.Revision != req.Expected:
		writeError(w, http.StatusConflict, "approval-changed", "the item changed; read it again")
		return
	}
	var done []map[string]string
	for _, g := range item.Groups {
		pw, ok := req.Passwords[g.Realm+"/"+g.Group]
		if !ok {
			continue
		}
		raw, _ := json.Marshal(map[string]string{"candidate": candidate, "realm": g.Realm, "group": g.Group, "password": pw})
		status, out := s.dispatch(r.Context(), ws, http.MethodPost, "/api/v1/t/"+tenant+"/apps/"+app+"/cd/approvals", nil, raw)
		clear(raw)
		if status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(out)
			return
		}
		done = append(done, map[string]string{"realm": g.Realm, "group": g.Group, "state": "approved"})
	}
	if len(done) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "passwords: give the password of at least one Group the item lists (key realm/group)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": control.ApprovalSecretGroup, "id": id, "groups": done})
}
