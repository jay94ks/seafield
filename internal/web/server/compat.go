// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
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

// Compat passwords (docs/reference/web-api/67-compat-passwords.md): the
// caller's own password for tools that cannot log in to the cluster. The
// list is GET /me/credentials, removal is POST /ops delete-compat-credential;
// only setting one needs the web, because the password goes to a voter
// first. The password is in memory for the one request and never stored.

const maxCompatExpiresIn = 3650 * 86400

type compatPasswordReq struct {
	OpID      string   `json:"opId"`
	Expected  uint64   `json:"expected"`
	Purposes  []string `json:"purposes"`
	Tenants   []string `json:"tenants,omitempty"`
	Cluster   bool     `json:"cluster,omitempty"`
	ReadOnly  bool     `json:"readOnly,omitempty"`
	ExpiresIn int64    `json:"expiresIn,omitempty"`
	Password  string   `json:"password,omitempty"`
	Generate  bool     `json:"generate,omitempty"`
}

func compatPurposes(p []string) ([]string, bool) {
	if len(p) == 1 && p[0] == access.CompatAllPurposes {
		return p, true
	}
	out := slices.Clone(p)
	slices.Sort(out)
	if len(out) == 0 || len(slices.Compact(slices.Clone(out))) != len(out) {
		return nil, false
	}
	for _, v := range out {
		if !slices.Contains(access.CompatPurposes, v) {
			return nil, false
		}
	}
	return out, true
}

// compatID is the credential a new compat password goes in: the one it
// replaces (it covers the same purposes), else a new name (as sfcli).
func compatID(u sfc.PublicUser, purposes []string) (string, error) {
	var replace []string
	for _, v := range u.Credentials {
		if v.Method != access.CompatPassword {
			continue
		}
		if slices.Contains(v.Purposes, access.CompatAllPurposes) || slices.Contains(purposes, access.CompatAllPurposes) || slices.ContainsFunc(v.Purposes, func(p string) bool { return slices.Contains(purposes, p) }) {
			replace = append(replace, v.ID)
		}
	}
	switch len(replace) {
	case 0:
	case 1:
		return replace[0], nil
	default:
		return "", &httpErr{http.StatusConflict, "compat-overlap", "these purposes are covered by " + strings.Join(replace, " and ") + "; delete all but one first"}
	}
	name := "compat-" + strings.Join(purposes, "-")
	if purposes[0] == access.CompatAllPurposes {
		name = "compat-all"
	}
	for i := 2; slices.ContainsFunc(u.Credentials, func(v access.PublicCredential) bool { return v.ID == name }); i++ {
		name = fmt.Sprintf("compat-%d", i)
	}
	return name, nil
}

func generateCompatPassword() ([]byte, error) {
	raw := make([]byte, 24)
	defer clear(raw)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	p := []byte(base64.RawURLEncoding.EncodeToString(raw))
	if !credentials.ValidCompatPassword(p) {
		return nil, errors.New("generated an unusable password")
	}
	return p, nil
}

// POST /me/compat-passwords {opId, expected, purposes, tenants?|cluster?,
// readOnly?, expiresIn?, password?|generate?} → {op, credential,
// password?}: password only when generate, in this one reply.
func (s *Server) handleCompatPassword(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req compatPasswordReq
	if !readJSON(w, r, &req) {
		return
	}
	password := []byte(req.Password)
	req.Password = ""
	defer clear(password)
	bad := func(msg string) { writeError(w, http.StatusBadRequest, "bad-request", msg) }
	purposes, ok := compatPurposes(req.Purposes)
	switch {
	case !ok:
		bad(`purposes: one or more of ` + strings.Join(access.CompatPurposes, ", ") + `, or ["*"]`)
		return
	case req.Cluster && len(req.Tenants) > 0:
		bad("give tenants or cluster, not both")
		return
	case req.ExpiresIn != 0 && (req.ExpiresIn < 60 || req.ExpiresIn > maxCompatExpiresIn):
		bad("expiresIn: 60 seconds to 3650 days, or 0 for never")
		return
	case req.Generate == (len(password) > 0):
		bad("give password or generate, one of them")
		return
	case !req.Generate && !credentials.ValidCompatPassword(password):
		writeError(w, http.StatusUnprocessableEntity, "invalid", fmt.Sprintf("a compat password has %d characters or more, does not start with %s and has no line breaks", credentials.MinCompatPassword, credentials.CompatTokenPrefix))
		return
	}
	req.Purposes = purposes
	var credential string
	var shown []byte
	defer func() { clear(shown) }()
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		me, err := c.OwnCredentials(ctx)
		if err != nil {
			return "", nil, 0, "", err
		}
		if me.Revision != req.Expected {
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
		id, err := compatID(me, purposes)
		if err != nil {
			return "", nil, 0, "", err
		}
		q := sfc.CompatStage{User: me.ID, Username: me.Username, Credential: id, Expected: me.Revision, Purposes: purposes, Tenants: tenants, Cluster: req.Cluster, ReadOnly: req.ReadOnly}
		if req.ExpiresIn != 0 {
			q.ExpiresAt = time.Now().Unix() + req.ExpiresIn
		}
		value := password
		if req.Generate {
			if value, err = generateCompatPassword(); err != nil {
				return "", nil, 0, "", err
			}
			shown = value
		}
		fact, err := c.StageCompatPassword(ctx, q, value)
		var se *sfc.Error
		if errors.As(err, &se) && se.Code == sfc.CodeCompatSameAsAccount {
			return "", nil, 0, "", &httpErr{http.StatusUnprocessableEntity, "compat-same-as-account", "that is your account password; a compat password must differ from it"}
		}
		if err != nil {
			return "", nil, 0, "", err
		}
		credential = id
		return sfc.ActionSetCompatPassword, fact, me.Revision, ws.user.Username, nil
	}, nil, func(o *store.Op) map[string]any {
		if credential == "" {
			return nil
		}
		out := map[string]any{"credential": credential}
		if shown != nil {
			out["password"] = string(shown)
		}
		return out
	})
}
