// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Compat tokens (docs/reference/web-api/69-compat-tokens.md): bearer
// tokens tools use with the account's username (docker login, automation).
// The web makes the token, shows it in this one reply and submits
// add-compat-token with only its SHA-256; the token is never stored. The
// list is the account's credentials, revoking is POST /ops
// delete-compat-credential.

type compatTokenReq struct {
	OpID      string   `json:"opId"`
	Expected  uint64   `json:"expected"`
	Purposes  []string `json:"purposes"`
	Tenants   []string `json:"tenants,omitempty"`
	Cluster   bool     `json:"cluster,omitempty"`
	ReadOnly  bool     `json:"readOnly,omitempty"`
	ExpiresIn int64    `json:"expiresIn,omitempty"`
	Label     string   `json:"label,omitempty"`
	Format    string   `json:"format,omitempty"`
}

// compatTokenID is the first free compat-token-N of the account.
func compatTokenID(creds []access.PublicCredential) string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("compat-token-%d", i)
		if !slices.ContainsFunc(creds, func(v access.PublicCredential) bool { return v.ID == id }) {
			return id
		}
	}
}

// POST /me/compat-tokens and POST /users/{u}/compat-tokens {opId,
// expected, purposes, tenants?|cluster?, readOnly?, expiresIn?, label?,
// format?} → {op, credential, token}: token only in this one reply.
func (s *Server) handleCompatToken(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req compatTokenReq
	if !readJSON(w, r, &req) {
		return
	}
	other := r.PathValue("u")
	bad := func(msg string) { writeError(w, http.StatusBadRequest, "bad-request", msg) }
	purposes, ok := compatPurposes(req.Purposes)
	switch {
	case !ok:
		bad(`purposes: one or more of ` + strings.Join(access.CompatPurposes, ", ") + `, or ["*"]`)
		return
	case req.Cluster && len(req.Tenants) > 0:
		bad("give tenants or cluster, not both")
		return
	case other != "" && !req.Cluster && len(req.Tenants) == 0:
		bad("for another account give tenants or cluster")
		return
	case req.ExpiresIn != 0 && (req.ExpiresIn < 60 || req.ExpiresIn > maxCompatExpiresIn):
		bad("expiresIn: 60 seconds to 3650 days, or 0 for never")
		return
	case req.Format != "" && req.Format != access.CompatTokenBearer && req.Format != access.CompatTokenPair:
		bad(`format: "bearer" or "pair"`)
		return
	}
	if req.Format == "" {
		req.Format = access.CompatTokenBearer
	}
	req.Purposes = purposes
	var credential string
	var shown []byte
	defer func() { clear(shown) }()
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		var target sfc.PublicUser
		var err error
		if other == "" {
			target, err = c.OwnCredentials(ctx)
		} else {
			var u sfc.User
			u, err = c.UserCredentials(ctx, other)
			target = access.PublicUserOf(u)
		}
		if err != nil {
			return "", nil, 0, "", err
		}
		if target.Revision != req.Expected {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "stale", "the account changed; reload it"}
		}
		tenants := slices.Clone(req.Tenants)
		if !req.Cluster && len(tenants) == 0 {
			list, err := c.Tenants(ctx)
			if err != nil {
				return "", nil, 0, "", err
			}
			for _, t := range list {
				if t.Role != "" {
					tenants = append(tenants, t.ID)
				}
			}
			if len(tenants) == 0 {
				return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "no-tenant", "you belong to no tenant; give tenants, or cluster as a system administrator"}
			}
		}
		slices.Sort(tenants)
		token, digest, err := credentials.NewCompatToken()
		if err != nil {
			return "", nil, 0, "", err
		}
		id := compatTokenID(target.Credentials)
		cr := access.Credential{ID: id, Method: access.CompatToken, Enabled: true, TokenFormat: req.Format, TokenDigest: digest,
			Label: req.Label, Purposes: purposes, Tenants: tenants, Cluster: req.Cluster, ReadOnly: req.ReadOnly}
		if len(cr.Tenants) == 0 {
			cr.Tenants = nil
		}
		if req.ExpiresIn != 0 {
			cr.ExpiresAt = time.Now().Unix() + req.ExpiresIn
		}
		credential, shown = id, token
		return sfc.ActionAddCompatToken, access.CompatTokenChange{User: target.ID, Credential: cr}, target.Revision, target.Username, nil
	}, nil, func(o *store.Op) map[string]any {
		if credential == "" || o.State == store.OpRejected {
			return nil
		}
		return map[string]any{"credential": credential, "token": string(shown)}
	})
}
