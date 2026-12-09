// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Approvals: the common approve · deny · wait contract
// (devel/design/approvals.md, A3). The web's own kinds ai-change (a
// coordinator proposal of the reader) and incident-action (an incident
// response waiting for approval) are read from web bbolt; sfcd's kinds come
// from its `approvals` method (approvals_sfcd.go). A web decision goes
// through the kind's own route, so its rules and records stay where they
// are; an sfcd decision is the item's own command.

const (
	approvalAIChange       = "ai-change"
	approvalIncidentAction = "incident-action"
)

type approvalScope struct {
	Level  string `json:"level"` // cluster, tenant, app
	Tenant string `json:"tenant,omitempty"`
	App    string `json:"app,omitempty"`
}

type approvalDecision struct {
	By     string `json:"by,omitempty"`
	At     int64  `json:"at,omitempty"` // Unix ms
	Reason string `json:"reason,omitempty"`
}

type approvalDecider struct {
	Role   string `json:"role"` // system-admin, tenant-admin, tenant, cd-approver, password
	Tenant string `json:"tenant,omitempty"`
}

type approvalWaiting struct {
	Kind string `json:"kind"`
	Op   string `json:"op,omitempty"`
}

type approvalCommand struct {
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type approvalItem struct {
	Kind        string            `json:"kind"`
	ID          string            `json:"id"`
	Scope       approvalScope     `json:"scope"`
	Subject     string            `json:"subject"`
	Effect      string            `json:"effect"`
	RequestedBy string            `json:"requestedBy"`
	RequestedAt int64             `json:"requestedAt"`
	ExpiresAt   int64             `json:"expiresAt"`
	State       string            `json:"state"`
	Decision    *approvalDecision `json:"decision,omitempty"`
	Deciders    []approvalDecider `json:"deciders"`
	Proof       string            `json:"proof"`
	CanDecide   bool              `json:"canDecide"`
	Waiting     []approvalWaiting `json:"waiting"`
	Revision    uint64            `json:"revision"`
	Approve     *approvalCommand  `json:"approve,omitempty"`
	Deny        *approvalCommand  `json:"deny,omitempty"`
	// Groups: the Secret Group approvals a secret-group item needs (its
	// approve takes one password for each, keyed "realm/group").
	Groups []approvalGroup `json:"groups,omitempty"`
	// ConfirmName: an irreversible ai-change needs this name typed again.
	ConfirmName string `json:"confirmName,omitempty"`
}

// basisRevision is a web item's Revision: the first 52 bits of its basis
// hash, so it changes whenever what would be approved changes and stays a
// safe JavaScript integer. 0 when nothing is waiting.
func basisRevision(hash string) uint64 {
	if len(hash) < 13 {
		return 0
	}
	v, err := strconv.ParseUint(hash[:13], 16, 64)
	if err != nil {
		return 0
	}
	return v
}

func approvalScopeOf(tenant, app string) approvalScope {
	switch {
	case tenant != "" && app != "":
		return approvalScope{Level: "app", Tenant: tenant, App: app}
	case tenant != "":
		return approvalScope{Level: "tenant", Tenant: tenant}
	}
	return approvalScope{Level: "cluster"}
}

func (s *Server) aiApprovalItem(ws *webSession, p *store.AIProposal) approvalItem {
	v := s.viewProposal(p)
	state := map[string]string{store.ProposalPending: "pending", store.ProposalApproved: "approved", store.ProposalRejected: "denied",
		store.ProposalExpired: "expired", store.ProposalInvalid: "withdrawn"}[v.State]
	if state == "" {
		state = "withdrawn"
	}
	it := approvalItem{Kind: approvalAIChange, ID: p.ID, Scope: approvalScopeOf(p.Tenant, ""), Subject: p.Title, Effect: p.Impact,
		RequestedBy: "ai", RequestedAt: p.CreatedAt.UnixMilli(), ExpiresAt: p.ExpiresAt.UnixMilli(), State: state,
		Deciders: []approvalDecider{{Role: "tenant", Tenant: p.Tenant}}, Proof: "none", Waiting: []approvalWaiting{}}
	if state == "pending" {
		it.CanDecide, it.Revision = true, basisRevision(p.BasisHash)
		if p.Irreversible {
			it.ConfirmName = p.ConfirmName
		}
	} else if !p.DecidedAt.IsZero() || p.Reason != "" {
		it.Decision = &approvalDecision{By: p.DecidedBy, Reason: p.Reason}
		if !p.DecidedAt.IsZero() {
			it.Decision.At = p.DecidedAt.UnixMilli()
		}
	}
	if p.Op != "" {
		it.Waiting = append(it.Waiting, approvalWaiting{Kind: "ai", Op: p.Op})
	}
	return it
}

func (s *Server) incidentApprovalItem(lang string, acc incidentAccess, in *store.Incident) (approvalItem, bool) {
	d := s.decisionNow(in)
	state := map[string]string{decisionPending: "pending", decisionApproved: "approved", decisionRejected: "denied", decisionExpired: "expired"}[d.Kind]
	if state == "" {
		return approvalItem{}, false // none, auto, stopped: nobody was asked
	}
	if state == "pending" && in.Approval == nil {
		return approvalItem{}, false
	}
	row := s.incidentRowOf(lang, in)
	it := approvalItem{Kind: approvalIncidentAction, ID: in.ID, Scope: approvalScopeOf(in.Tenant, in.App), Subject: render(lang, titlePhrase(in)),
		Effect: row.Mitigation, RequestedBy: "incident", RequestedAt: in.At.UnixMilli(), State: state, Proof: "none", Waiting: []approvalWaiting{}}
	if !d.ExpiresAt.IsZero() {
		it.ExpiresAt = d.ExpiresAt.UnixMilli()
	}
	if in.Scope == "app" {
		it.Deciders = []approvalDecider{{Role: "tenant-admin", Tenant: in.Tenant}}
	} else {
		it.Deciders = []approvalDecider{{Role: "system-admin"}}
	}
	if state == "pending" {
		it.CanDecide, it.Revision = acc.can(in, true), basisRevision(in.Approval.BasisHash)
	} else {
		it.Decision = &approvalDecision{By: d.By, Reason: d.Reason}
		if !d.At.IsZero() {
			it.Decision.At = d.At.UnixMilli()
		}
	}
	if in.Op != "" {
		it.Waiting = append(it.Waiting, approvalWaiting{Kind: "incident", Op: in.Op})
	}
	return it, true
}

// GET /approvals?kind=&state=&tenant= and GET /t/{t}/approvals: the web's
// items the reader may see, newest first. state is pending (default), a
// state word, or all; kind narrows to one kind (repeatable).
func (s *Server) handleApprovals(w http.ResponseWriter, r *http.Request, ws *webSession) {
	q := r.URL.Query()
	tenant := r.PathValue("t")
	if tenant == "" {
		tenant = q.Get("tenant")
	}
	states := q["state"]
	if len(states) == 0 {
		states = []string{"pending"}
	}
	kinds := q["kind"]
	want := func(it approvalItem) bool {
		return (len(kinds) == 0 || slices.Contains(kinds, it.Kind)) && (slices.Contains(states, "all") || slices.Contains(states, it.State)) &&
			(tenant == "" || it.Scope.Tenant == tenant)
	}
	items := []approvalItem{}
	wantSfcdKinds, sfcdKind := sfcdKinds(kinds)
	wantSfcdStates, sfcdState := sfcdStates(states)
	needAcc := len(kinds) == 0 || slices.Contains(kinds, approvalIncidentAction) || sfcdKind && sfcdState
	var acc incidentAccess
	if needAcc {
		var err error
		if acc, err = s.incidentAccessOf(r, ws); err != nil {
			s.writeBackendError(w, ws, err)
			return
		}
	}
	if sfcdKind && sfcdState {
		scopes := []string{tenant}
		if tenant == "" {
			scopes = approvalScopes(acc, "")
		}
		ctx, cancel := s.callCtx(r)
		var got []control.Approval
		err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
			var err error
			got, err = sfcdApprovals(ctx, c, scopes, wantSfcdKinds, wantSfcdStates, 500)
			return err
		})
		cancel()
		if err != nil {
			s.writeBackendError(w, ws, err)
			return
		}
		for _, a := range got {
			if it := sfcdApprovalItem(a); want(it) {
				items = append(items, it)
			}
		}
	}
	if len(kinds) == 0 || slices.Contains(kinds, approvalAIChange) {
		ps, err := s.opt.Store.ListUserAIProposals(ws.user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		for _, p := range ps {
			if it := s.aiApprovalItem(ws, p); want(it) {
				items = append(items, it)
			}
		}
	}
	if len(kinds) == 0 || slices.Contains(kinds, approvalIncidentAction) {
		all, err := s.opt.Store.ListIncidents()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		lang := s.requestLang(r, ws)
		for _, in := range all {
			if !acc.can(in, false) {
				continue
			}
			if it, ok := s.incidentApprovalItem(lang, acc, in); ok && want(it) {
				items = append(items, it)
			}
		}
	}
	slices.SortStableFunc(items, func(a, b approvalItem) int {
		if a.RequestedAt != b.RequestedAt {
			return int(b.RequestedAt - a.RequestedAt)
		}
		return strings.Compare(a.Kind+"/"+a.ID, b.Kind+"/"+b.ID)
	})
	if len(items) > 500 {
		items = items[:500]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "asOf": rfc3339(s.now())})
}

// POST /approvals/{kind}/{id}/approve {opId, expected, reason?,
// confirmName?, passwords?} and …/deny {expected, reason?}: one decision,
// checked against the item's revision (409 approval-changed when it moved),
// then sent through the kind's own route on the reader's session. An
// approval that sends a change needs opId; the same opId gives back the
// same op (a lost answer is resent with it, never with a new one).
func (s *Server) handleApprovalDecision(approve bool) func(w http.ResponseWriter, r *http.Request, ws *webSession) {
	return func(w http.ResponseWriter, r *http.Request, ws *webSession) {
		var req approvalDecisionReq
		if !readJSON(w, r, &req) {
			return
		}
		if !utf8.ValidString(req.Reason) || utf8.RuneCountInString(req.Reason) > 300 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "reason: at most 300 characters")
			return
		}
		kind, id := r.PathValue("kind"), r.PathValue("id")
		var method, path string
		var body any
		switch kind {
		case approvalAIChange:
			p, err := s.opt.Store.GetAIProposal(ws.user.ID, id)
			if err != nil {
				writeError(w, http.StatusNotFound, "not-found", "no such approval")
				return
			}
			repeat := approve && p.State == store.ProposalApproved && p.Op == req.OpID && req.OpID != ""
			if !repeat && basisRevision(p.BasisHash) != req.Expected && s.viewProposal(p).State == store.ProposalPending {
				writeError(w, http.StatusConflict, "approval-changed", "the item changed; read it again")
				return
			}
			path = "/api/v1/ai/proposals/" + id
			if approve {
				path, body = path+"/approve", map[string]any{"opId": req.OpID, "basisHash": p.BasisHash, "confirmName": req.ConfirmName}
			} else {
				path, body = path+"/reject", map[string]any{"reason": req.Reason}
			}
		case approvalIncidentAction:
			in, err := s.opt.Store.GetIncident(id)
			if err != nil {
				writeError(w, http.StatusNotFound, "not-found", "no such approval")
				return
			}
			basis := ""
			if in.Approval != nil {
				basis = in.Approval.BasisHash
			}
			repeat := approve && in.Decision.Kind == decisionApproved && in.OpID == req.OpID && req.OpID != ""
			if !repeat && basis != "" && basisRevision(basis) != req.Expected {
				writeError(w, http.StatusConflict, "approval-changed", "the item changed; read it again")
				return
			}
			path = "/api/v1/incidents/" + id
			if approve {
				path, body = path+"/approve", map[string]any{"opId": req.OpID, "basisHash": basis}
			} else {
				// The incident screen's reasons are fixed; free text is "other".
				reason := map[string]any{"reason": "not-now"}
				if note := strings.TrimSpace(req.Reason); note != "" {
					if utf8.RuneCountInString(note) > 256 {
						writeError(w, http.StatusUnprocessableEntity, "invalid", "reason: at most 256 characters for an incident")
						return
					}
					reason = map[string]any{"reason": "other", "note": note}
				}
				path, body = path+"/reject", reason
			}
		default:
			if !slices.Contains(control.ApprovalKinds, kind) {
				writeError(w, http.StatusNotFound, "not-found", "no such approval kind")
				return
			}
			s.sfcdDecision(w, r, ws, approve, kind, id, req)
			return
		}
		method = http.MethodPost
		raw, _ := json.Marshal(body)
		status, out := s.dispatch(r.Context(), ws, method, path, nil, raw)
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(out)
	}
}
