// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/hex"
	"github.com/jay94ks/seafield/internal/logsub"
	"net/http"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

type selfPasswordReq struct {
	OpID       string `json:"opId"`
	Expected   uint64 `json:"expected"`
	Password   string `json:"password"`
	Current    string `json:"current,omitempty"`
	Credential string `json:"credential"`
	// Key, Challenge and Proof are the key proof of an account that has no
	// password yet (hex): the browser signs access.SelfPasswordProofBytes.
	Key       string `json:"key,omitempty"`
	Challenge string `json:"challenge,omitempty"`
	Proof     string `json:"proof,omitempty"`
}

// POST /api/v1/me/password: the signed-in account sets or changes its own
// password. An account with a password sends `current`; one without sends
// the key proof. The old password is turned off in the same change.
func (s *Server) handleOwnPassword(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req selfPasswordReq
	if !readJSON(w, r, &req) {
		return
	}
	q := sfc.SelfPasswordStage{Password: []byte(req.Password), Current: []byte(req.Current), Credential: req.Credential, Key: req.Key}
	req.Password, req.Current = "", ""
	defer q.Destroy()
	bad := func(msg string) { refusePassword(w, r, http.StatusBadRequest, "bad-request", msg) }
	if !access.ValidSelfPassword(q.Password) {
		refusePassword(w, r, http.StatusUnprocessableEntity, "password-too-short", "the password needs at least 6 characters")
		return
	}
	if !sfc.ValidSelfPasswordName(q.Credential) {
		bad("credential must be password-YYYYMMDDHHMMSS")
		return
	}
	var err error
	if req.Challenge != "" || req.Proof != "" || q.Key != "" {
		if q.Challenge, err = hex.DecodeString(req.Challenge); err != nil || len(q.Challenge) != 32 {
			bad("challenge must be 32 bytes in hex")
			return
		}
		if q.Proof, err = hex.DecodeString(req.Proof); err != nil || len(q.Proof) != 64 || q.Key == "" {
			bad("proof must be a 64 byte signature in hex, with the key's ID")
			return
		}
	} else if len(q.Current) == 0 {
		bad("send the current password, or a key proof when the account has no password")
		return
	}
	var credential string
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		staged, err := c.StageSelfPassword(ctx, q)
		if err != nil {
			return "", nil, 0, "", err
		}
		credential = staged.Fact.Request.Credential
		return sfc.ActionIssueInitialCredential, staged.Fact, req.Expected, ws.user.Username, nil
	}, nil, func(*store.Op) map[string]any {
		if credential == "" {
			return nil
		}
		return map[string]any{"credential": credential}
	})
}

type userPasswordReq struct {
	OpID     string `json:"opId"`
	Password string `json:"password"`
}

// POST /api/v1/users/{u}/password (system administrator): sets the
// account's password, replacing an enabled one in the same change (a reset).
// It uses the same two sfcd calls as `sfcli user issue-password`.
func (s *Server) handleUserPassword(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req userPasswordReq
	if !readJSON(w, r, &req) {
		return
	}
	password := []byte(req.Password)
	req.Password = ""
	defer clear(password)
	if !access.ValidSelfPassword(password) {
		refusePassword(w, r, http.StatusUnprocessableEntity, "password-too-short", "the password needs at least 6 characters")
		return
	}
	username := r.PathValue("u")
	var credential string
	body := userPasswordReq{OpID: req.OpID}
	s.sharedCreateWith(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		staged, err := c.StageReplacePassword(ctx, username, password)
		if err != nil {
			return "", nil, 0, "", err
		}
		credential = staged.Fact.Request.Credential
		return sfc.ActionIssueInitialCredential, staged.Fact, staged.Expected, username, nil
	}, nil, func(*store.Op) map[string]any {
		if credential == "" {
			return nil
		}
		return map[string]any{"credential": credential}
	})
}

// refusePassword answers a password request's refusal and logs the check that
// refused it (the message is a fixed text: never the password, key or proof).
func refusePassword(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	logsub.Debugf(logsub.Web, "%s %s refused (%d %s): %s", r.Method, r.URL.Path, status, code, msg)
	writeError(w, status, code, msg)
}
