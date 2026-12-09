// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Recovery cards (docs/reference/web-api/65-recovery-cards.md). The web
// only passes requests to sfcd: a card's values and what the person types
// are in memory for the one request and go nowhere else.

// methodRecovery is the login a right recovery answer opens: its sfcd
// session has only Scope recover, and the web serves it recoveryRoutes.
const methodRecovery = "recovery"

// recoveryRoutes are what a recovery login may call (r.Pattern).
var recoveryRoutes = []string{
	"GET /api/v1/auth/session",
	"GET /api/v1/me/credentials",
	"POST /api/v1/ops",
	"GET /api/v1/ops/{id}",
	"POST /api/v1/auth/recovery/password",
}

// recoveryActions are the changes a recovery login may submit.
var recoveryActions = []string{sfc.ActionAddCredential, sfc.ActionDisableCredential}

func writeRecoveryOnly(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, "recovery-only", "a recovery login only replaces its own lost login methods; log in again with the new key or password")
}

// recoveryAllowed: ws may serve r.
func recoveryAllowed(ws *webSession, r *http.Request) bool {
	return ws.method != methodRecovery || slices.Contains(recoveryRoutes, r.Pattern)
}

type recoveryChallengeReq struct {
	Username string `json:"username"`
}

// POST /api/v1/auth/recovery/challenge (no session): the ten cells to ask.
func (s *Server) handleRecoveryChallenge(w http.ResponseWriter, r *http.Request) {
	var req recoveryChallengeReq
	if !readJSON(w, r, &req) {
		return
	}
	if req.Username == "" || len(req.Username) > 63 {
		writeError(w, http.StatusBadRequest, "bad-request", "username is required")
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	conn, err := s.opt.Client.Dial(ctx)
	if err != nil {
		s.writeBackendError(w, nil, err)
		return
	}
	t, err := conn.RecoveryChallenge(ctx, req.Username)
	if err != nil {
		conn.Close()
		s.writeBackendError(w, nil, err)
		return
	}
	p := &pendingLogin{method: methodRecovery, username: req.Username, conn: conn, recovery: &t}
	p.ticket.Deadline = t.Deadline
	s.sessions.addPending(p)
	cells := make([]int, len(t.Question))
	for i, c := range t.Question {
		cells[i] = int(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticketId": p.id, "cells": cells, "deadline": rfc3339(p.deadline)})
}

type recoveryAnswerReq struct {
	TicketID string `json:"ticketId"`
	Serial   string `json:"serial"`
	Answers  []int  `json:"answers"`
}

// POST /api/v1/auth/recovery/answer (no session): sent to sfcd once. A
// right answer answers the new card and opens a recovery login (cookie).
func (s *Server) handleRecoveryAnswer(w http.ResponseWriter, r *http.Request) {
	var req recoveryAnswerReq
	if !readJSON(w, r, &req) {
		return
	}
	serial := req.Serial
	req.Serial = ""
	var answers sfc.RecoveryAnswers
	defer clear(answers[:])
	ok := len(req.Answers) == len(answers) && serial != "" && len(serial) <= 16
	for i := 0; ok && i < len(answers); i++ {
		ok = req.Answers[i] >= 0 && req.Answers[i] <= 255
		answers[i] = uint8(req.Answers[i])
	}
	clear(req.Answers)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "serial and ten answers (0–255) are required")
		return
	}
	p := s.sessions.takePending(req.TicketID)
	if p == nil || p.method != methodRecovery || p.recovery == nil {
		if p != nil {
			p.conn.Close()
		}
		writeError(w, http.StatusUnauthorized, "ticket-expired", "the recovery question is missing or expired; start again")
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	res, err := p.conn.RecoveryAnswer(s.loginContext(ctx, r), *p.recovery, serial, answers)
	defer res.Card.Destroy()
	if err != nil {
		p.conn.Close()
		s.writeBackendError(w, nil, err)
		return
	}
	if !res.Matched {
		p.conn.Close()
		s.log.Info("recovery answer wrong", "user", p.username, "left", res.Left)
		writeJSON(w, http.StatusOK, map[string]any{"matched": false, "left": res.Left})
		return
	}
	u := sessionUser{ID: res.Session.User, Username: p.username}
	id, ws, err := s.sessions.start(p, u, time.Unix(res.Session.ExpiresAt, 0))
	if err != nil {
		p.conn.Close()
		s.log.Error("store session", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "could not record the session")
		return
	}
	s.setCookie(w, r, id, ws.expiry())
	s.log.Info("recovered", "user", p.username)
	writeJSON(w, http.StatusOK, map[string]any{
		"matched":   true,
		"card":      cardView(res.Card),
		"expiresAt": rfc3339(ws.expiry()),
		"user":      map[string]string{"id": u.ID, "username": u.Username},
	})
}

// cardView is a card's values as the one reply shows them.
func cardView(c *sfc.RecoveryCardSheet) map[string]any {
	values := make([]int, len(c.Values))
	for i, v := range c.Values {
		values[i] = int(v)
	}
	return map[string]any{"serial": c.Serial, "issuedAt": rfc3339(time.Unix(c.IssuedAt, 0)), "values": values}
}

type recoveryPasswordReq struct {
	OpID     string `json:"opId"`
	Expected uint64 `json:"expected"`
	Password string `json:"password"`
}

// POST /api/v1/auth/recovery/password (recovery login): a new password,
// which turns the enabled one off in the same change.
func (s *Server) handleRecoveryPassword(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if ws.method != methodRecovery {
		writeError(w, http.StatusForbidden, "denied", "only a recovery login sets its password here")
		return
	}
	var req recoveryPasswordReq
	if !readJSON(w, r, &req) {
		return
	}
	password := []byte(req.Password)
	req.Password = ""
	defer clear(password)
	if len(password) == 0 || len(password) > 1024 {
		writeError(w, http.StatusBadRequest, "bad-request", "password is required")
		return
	}
	var credential string
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		staged, err := c.StageOwnPassword(ctx, password)
		if err != nil {
			return "", nil, 0, "", err
		}
		credential = staged.Fact.Request.Credential
		return sfc.ActionIssueInitialCredential, staged.Fact, req.Expected, ws.user.Username, nil
	}, nil, func(o *store.Op) map[string]any {
		if credential == "" {
			return nil
		}
		return map[string]any{"credential": credential}
	})
}

// POST /api/v1/me/recovery-card: the caller's first card, for its first
// key or password.
func (s *Server) handleOwnRecoveryCard(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.writeFirstCard(w, r, ws, "")
}

// POST /api/v1/users/{u}/recovery-card (system administrator): the first
// card of a new account, given with its first password.
func (s *Server) handleUserRecoveryCard(w http.ResponseWriter, r *http.Request, ws *webSession) {
	s.writeFirstCard(w, r, ws, r.PathValue("u"))
}

// writeFirstCard answers username's first card ("": the caller's own).
func (s *Server) writeFirstCard(w http.ResponseWriter, r *http.Request, ws *webSession, username string) {
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var card sfc.FirstRecoveryCard
	defer card.Card.Destroy()
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		user := ws.user.ID
		if username != "" {
			u, err := c.UserCredentials(ctx, username)
			if err != nil {
				return err
			}
			user = u.ID
		}
		var err error
		card, err = c.RecoveryCardNew(ctx, user)
		return err
	})
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"credential": card.Credential, "card": cardView(&card.Card)})
}
