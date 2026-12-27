// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The web's automation account. Scheduled work has no person
// to sign it, so the web logs in to an ordinary sfcd account with a key
// pair it made itself. The private key (an Ed25519 seed) is the sealed file
// automationKey and never leaves the daemon; bbolt holds the account name
// and the public key. Registering the public key on the account (put-user),
// its action scope (set-account-scope), key-only and memberships are the
// administrator's own signed ops: sfcd decides what the account may do,
// and the web gives it no authority of its own.

const (
	automationKey = "automation-key"
	// automationBorrowKey is the seed of the account's borrow key, which
	// sfcd knows as a credential whose action list is only
	// borrow-provider-key (provider_keys.go).
	automationBorrowKey = "automation-borrow-key"
	// ErrAutomationMissing is the run error when no automation account is
	// set up.
	ErrAutomationMissing = "automation-account-missing"
	// ErrAutomationLogin is the run error when the account could not log in
	// (key not registered, revoked, scope, sfcd down).
	ErrAutomationLogin = "automation-login-failed"
)

var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type automationView struct {
	Configured  bool   `json:"configured"`
	SealReady   bool   `json:"sealReady"`
	Username    string `json:"username,omitempty"`
	UserID      string `json:"userId,omitempty"`
	PublicKey   string `json:"publicKey,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// BorrowPublicKey is registered as a second credential with
	// BorrowOperations as its action list (add-credential Operations).
	BorrowPublicKey   string   `json:"borrowPublicKey,omitempty"`
	BorrowFingerprint string   `json:"borrowFingerprint,omitempty"`
	BorrowOperations  []string `json:"borrowOperations,omitempty"`
	// Operations is the action list the ordinary key is registered with
	// (add-credential Operations, automationOperations).
	Operations []string `json:"operations,omitempty"`
	// The registered ordinary key, on GET: Registered false while the
	// account does not have it; Unrestricted a key without a list (it may
	// do everything); Missing what its list leaves out.
	Key       *automationKeyState    `json:"key,omitempty"`
	CreatedBy string                 `json:"createdBy,omitempty"`
	CreatedAt string                 `json:"createdAt,omitempty"`
	LastCheck *store.AutomationCheck `json:"lastCheck,omitempty"`
}

type automationKeyState struct {
	Registered   bool     `json:"registered"`
	Unrestricted bool     `json:"unrestricted"`
	Missing      []string `json:"missing,omitempty"`
	SystemAdmin  bool     `json:"systemAdmin"`
}

// automationKeyOf reads how the automation key is registered, through the
// caller's (administrator's) session; nil when sfcd does not say.
func (s *Server) automationKeyOf(ctx context.Context, ws *webSession, v automationView) *automationKeyState {
	var u sfc.User
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		u, err = c.UserCredentials(ctx, v.Username)
		return err
	})
	if err != nil {
		return nil
	}
	out := &automationKeyState{SystemAdmin: u.SystemAdmin}
	for _, cr := range u.Credentials {
		if !cr.Enabled || hex.EncodeToString(cr.PublicKey[:]) != v.PublicKey {
			continue
		}
		out.Registered, out.Unrestricted = true, cr.Operations == nil
		for _, op := range automationOperations() {
			if lacksOperation(cr.Operations, op) {
				out.Missing = append(out.Missing, op)
			}
		}
	}
	return out
}

func keyFingerprint(pubHex string) string {
	raw, _ := hex.DecodeString(pubHex)
	h := sha256.Sum256(raw)
	s := hex.EncodeToString(h[:])
	return "SHA256:" + s[:8] + "…" + s[len(s)-8:]
}

func (s *Server) automationRow() *store.Automation {
	a, err := s.opt.Store.GetAutomation()
	if err != nil {
		s.log.Error("automation row", "err", err)
		return nil
	}
	return a
}

func (s *Server) automationView() automationView {
	v := automationView{SealReady: s.opt.Seal.Ready()}
	if a := s.automationRow(); a != nil {
		v.UserID = a.UserID
		v.Configured, v.Username, v.PublicKey, v.Fingerprint = true, a.Username, a.PublicKey, keyFingerprint(a.PublicKey)
		v.CreatedBy, v.CreatedAt, v.LastCheck = a.CreatedBy, rfc3339(a.CreatedAt), a.LastCheck
		v.Operations = automationOperations()
		if a.BorrowPublicKey != "" {
			v.BorrowPublicKey, v.BorrowFingerprint, v.BorrowOperations = a.BorrowPublicKey, keyFingerprint(a.BorrowPublicKey), borrowOperations()
		}
	}
	return v
}

// GET /system/automation (system admin) → automationView.
func (s *Server) handleGetAutomation(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	v := s.automationView()
	if v.Configured {
		ctx, cancel := s.callCtx(r)
		defer cancel()
		v.Key = s.automationKeyOf(ctx, ws, v)
	}
	writeJSON(w, http.StatusOK, v)
}

// PUT /system/automation {username, rotate?} (system admin): name the
// account and make its two key pairs. New keys are made the first time,
// when the name changes, or with rotate; otherwise the keys stay. The
// answer carries the public keys to register on the account: publicKey as
// an ordinary credential (put-user, add-credential), borrowPublicKey as a
// credential whose action list is borrowOperations (add-credential
// Operations ["borrow-provider-key"]) so the web can borrow DNS and ACME
// keys (devel/design/provider-accounts.md §4). A replaced key stays
// registered in sfcd until the administrator removes it.
func (s *Server) handlePutAutomation(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Username string `json:"username"`
		Rotate   bool   `json:"rotate"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	if !usernameRE.MatchString(req.Username) {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "username: lowercase letters, digits, . _ -, at most 64")
		return
	}
	if !s.opt.Seal.Ready() {
		writeError(w, http.StatusServiceUnavailable, "seal-unavailable", "the automation key is sealed with the web's seal key, which is not ready")
		return
	}
	before := s.automationRow()
	keep := false
	if before != nil && before.Username == req.Username && !req.Rotate {
		_, err := s.opt.Seal.Get(automationKey)
		keep = err == nil
	}
	if keep && before.BorrowPublicKey != "" {
		if _, err := s.opt.Seal.Get(automationBorrowKey); err == nil {
			writeJSON(w, http.StatusOK, s.automationView())
			return
		}
	}
	a := &store.Automation{Username: req.Username, CreatedByID: ws.user.ID, CreatedBy: ws.user.Username, CreatedAt: s.now()}
	if keep {
		// an older row without the borrow key: only that key is made
		a = before
	} else {
		pub, err := s.sealNewKey(automationKey)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not make and seal the key")
			return
		}
		a.PublicKey = hex.EncodeToString(pub)
	}
	borrow, err := s.sealNewKey(automationBorrowKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not make and seal the borrow key")
		return
	}
	a.BorrowPublicKey = hex.EncodeToString(borrow)
	s.providerKeys.drop()
	if err := s.opt.Store.PutAutomation(a); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var prev any
	if before != nil {
		prev = map[string]any{"username": before.Username, "fingerprint": keyFingerprint(before.PublicKey)}
	}
	// The watcher's kept session is the old account's or key's: log in
	// again with this one.
	s.dropWatchSession()
	s.audit(ws, "", "automation", "key", req.Username, prev, map[string]any{"username": a.Username, "fingerprint": keyFingerprint(a.PublicKey), "borrowFingerprint": keyFingerprint(a.BorrowPublicKey)})
	writeJSON(w, http.StatusOK, s.automationView())
}

// DELETE /system/automation (system admin): forget the account and remove
// the sealed key → 204. Scheduled work stops; the public key stays
// registered in sfcd until the administrator removes it there.
func (s *Server) handleDeleteAutomation(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	before := s.automationRow()
	if before == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for _, k := range []string{automationKey, automationBorrowKey} {
		if err := s.opt.Seal.Delete(k); err != nil && !errors.Is(err, seal.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal", "could not remove the sealed key")
			return
		}
	}
	s.providerKeys.drop()
	if err := s.opt.Store.PutAutomation(nil); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// The watcher stops reading with the removed account's kept session
	// (otherwise it reads on until that session ends, and alerts-blind
	// never opens).
	s.dropWatchSession()
	s.audit(ws, "", "automation", "delete", before.Username, map[string]any{"username": before.Username, "fingerprint": keyFingerprint(before.PublicKey)}, nil)
	w.WriteHeader(http.StatusNoContent)
}

// POST /system/automation/check (system admin): log in as the account now
// and ask whoami → {ok, user?, username?, systemAdmin?, error?}. Also
// recorded as lastCheck.
func (s *Server) handleCheckAutomation(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	if s.automationRow() == nil {
		writeError(w, http.StatusConflict, "not-configured", "make the automation key first")
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	as, err := s.automationLogin(ctx, "check")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": automationErrorCode(err)})
		return
	}
	defer as.conn.Close()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": as.user.ID, "username": as.user.Username, "systemAdmin": as.user.SystemAdmin})
}

// errAutomationMissing: no account set up, or its sealed key is gone.
var errAutomationMissing = errors.New(ErrAutomationMissing)

// automationErrorCode is the short code shown for a failed login: the
// sfcd code when there is one (denied, unauthenticated, …).
func automationErrorCode(err error) string {
	var me *sfc.Error
	switch {
	case errors.Is(err, errAutomationMissing):
		return ErrAutomationMissing
	case errors.Is(err, seal.ErrUnavailable):
		return "seal-unavailable"
	case errors.As(err, &me):
		return string(me.Code)
	}
	return ErrAutomationLogin
}

// automationLogin opens a new connection and logs in as the automation
// account with its sealed key (sfcd's key login: challenge, then the
// signed proof). The session is not a browser login: it has no cookie and
// the caller closes ws.conn when done. reason says what it is for and is
// kept with lastCheck.
func (s *Server) automationLogin(ctx context.Context, reason string) (*webSession, error) {
	ws, err := s.automationLoginOnce(ctx)
	check := &store.AutomationCheck{At: s.now(), OK: err == nil, Reason: reason}
	if err != nil {
		check.Error = automationErrorCode(err)
	} else {
		check.User = ws.user.ID
	}
	if a := s.automationRow(); a != nil {
		a.LastCheck = check
		if err == nil {
			a.UserID = ws.user.ID
		}
		if perr := s.opt.Store.PutAutomation(a); perr != nil {
			s.log.Error("automation check", "err", perr)
		}
	}
	if err != nil {
		s.log.Warn("automation login", "reason", reason, "err", check.Error)
	}
	return ws, err
}

func (s *Server) automationLoginOnce(ctx context.Context) (*webSession, error) {
	a := s.automationRow()
	if a == nil {
		return nil, errAutomationMissing
	}
	ws, err := s.keyLogin(ctx, a.Username, automationKey, a.PublicKey, "automation")
	if err == nil {
		ws.conn = s.guardAutomation(ctx, ws.conn)
	}
	return ws, err
}

// sealNewKey makes an Ed25519 key pair, seals its seed as name and returns
// the public half.
func (s *Server) sealNewKey(name string) (ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	seed := priv.Seed()
	err = s.opt.Seal.Put(name, seed)
	clear(seed)
	clear(priv)
	return pub, err
}

// keyLogin logs in as username with the sealed seed sealName, whose public
// half must be pubHex.
func (s *Server) keyLogin(ctx context.Context, username, sealName, pubHex, method string) (*webSession, error) {
	seed, err := s.opt.Seal.Get(sealName)
	if errors.Is(err, seal.ErrNotFound) {
		return nil, errAutomationMissing
	}
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("automation key: wrong size")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	defer clear(priv)
	var pub [32]byte
	copy(pub[:], priv.Public().(ed25519.PublicKey))
	if hex.EncodeToString(pub[:]) != pubHex {
		return nil, errors.New("automation key does not match the recorded public key")
	}
	conn, err := s.opt.Client.Dial(ctx)
	if err != nil {
		return nil, err
	}
	t, err := conn.Challenge(ctx, username, pub)
	if err != nil {
		conn.Close()
		return nil, err
	}
	proof := sfc.NewKeyProof(t)
	proof.Signature = ed25519.Sign(priv, sfc.KeyProofSigningBytes(proof))
	sess, err := conn.Login(ctx, t, proof)
	if err != nil {
		conn.Close()
		return nil, err
	}
	who, err := conn.Whoami(ctx)
	if err != nil {
		conn.Close()
		return nil, err
	}
	u := sessionUser{ID: who.User.ID, Username: who.User.Username, SystemAdmin: who.User.SystemAdmin}
	if u.ID == "" {
		u.ID = sess.User
	}
	return &webSession{method: method, user: u, expiresAt: time.Unix(sess.ExpiresAt, 0), conn: conn}, nil
}
