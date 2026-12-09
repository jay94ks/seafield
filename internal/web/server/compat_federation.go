// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/federation"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// External JWT exchange rules (docs/reference/web-api/70-compat-
// federation.md): an outside issuer's JWT (a CI's OIDC token) exchanged
// for an access token of the account. The web reads the pasted JWK/JWKS,
// keeps its public members only and submits add-compat-federation or
// change-compat-federation-keys. The list is the account's credentials.

const maxFederationClaims, maxFederationKeys = 8, 8

type federationClaimReq struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Prefix bool   `json:"prefix,omitempty"`
}

type compatFederationReq struct {
	OpID             string               `json:"opId"`
	Expected         uint64               `json:"expected"`
	Name             string               `json:"name,omitempty"`
	Purposes         []string             `json:"purposes"`
	Tenants          []string             `json:"tenants,omitempty"`
	Cluster          bool                 `json:"cluster,omitempty"`
	ReadOnly         bool                 `json:"readOnly,omitempty"`
	ExpiresIn        int64                `json:"expiresIn,omitempty"`
	Label            string               `json:"label,omitempty"`
	Issuer           string               `json:"issuer"`
	Audience         string               `json:"audience"`
	Claims           []federationClaimReq `json:"claims"`
	Keys             string               `json:"keys"`
	Kid              string               `json:"kid,omitempty"`
	MaxAccessSeconds int64                `json:"maxAccessSeconds,omitempty"`
}

// jwkMembers is a key's public members, all a stored key keeps (as sfcli).
type jwkMembers struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg,omitempty"`
	D   string `json:"d,omitempty"`
	P   string `json:"p,omitempty"`
	Q   string `json:"q,omitempty"`
}

func jwkAlg(k jwkMembers) string {
	if k.Alg != "" {
		return k.Alg
	}
	switch {
	case k.Kty == "OKP" && k.Crv == "Ed25519":
		return federation.AlgEdDSA
	case k.Kty == "EC" && k.Crv == "P-256":
		return federation.AlgES256
	case k.Kty == "RSA":
		return federation.AlgRS256
	}
	return ""
}

// federationKeys reads a pasted JWK or JWKS ({"keys":[…]}); kid names a
// single JWK that has none. Only public members are kept.
func federationKeys(raw, kid string) ([]access.FederationKey, *httpErr) {
	invalid := func(msg string) *httpErr { return &httpErr{http.StatusUnprocessableEntity, "invalid-jwk", msg} }
	var doc struct {
		Keys []jwkMembers `json:"keys"`
	}
	var list []jwkMembers
	if json.Unmarshal([]byte(raw), &doc) == nil && doc.Keys != nil {
		if kid != "" {
			return nil, &httpErr{http.StatusBadRequest, "bad-request", "kid is for a single JWK; a JWKS names each key's kid"}
		}
		list = doc.Keys
	} else {
		var one jwkMembers
		if json.Unmarshal([]byte(raw), &one) != nil {
			return nil, invalid("keys: neither a JWK nor a JWKS document")
		}
		if one.Kid == "" {
			one.Kid = kid
		}
		list = []jwkMembers{one}
	}
	if len(list) == 0 || len(list) > maxFederationKeys {
		return nil, invalid(fmt.Sprintf("keys: 1 to %d keys", maxFederationKeys))
	}
	var out []access.FederationKey
	for _, k := range list {
		if k.D != "" || k.P != "" || k.Q != "" {
			return nil, invalid("keys: a private key; give the public key only")
		}
		if k.Kid == "" {
			return nil, invalid("keys: a key has no kid; give kid")
		}
		alg := jwkAlg(k)
		public := k
		public.Kid, public.Alg = "", ""
		jwk, _ := json.Marshal(public)
		if _, err := federation.PublicKey(alg, jwk); err != nil {
			return nil, invalid("key " + k.Kid + ": not a usable EdDSA, ES256 or RS256 (2048–4096 bit) public key")
		}
		out = append(out, access.FederationKey{Kid: k.Kid, Alg: alg, JWK: string(jwk)})
	}
	return out, nil
}

// federationClaims: a sub rule required; a sub prefix must say more than
// its kind ("repo:" would take every repository).
func federationClaims(in []federationClaimReq) ([]access.FederationClaim, *httpErr) {
	if len(in) == 0 || len(in) > maxFederationClaims {
		return nil, &httpErr{http.StatusBadRequest, "bad-request", fmt.Sprintf("claims: 1 to %d rules", maxFederationClaims)}
	}
	out := make([]access.FederationClaim, 0, len(in))
	for _, c := range in {
		if c.Name == "" || c.Value == "" {
			return nil, &httpErr{http.StatusBadRequest, "bad-request", "claims: each rule has a name and a value"}
		}
		if c.Name == "sub" && c.Prefix && strings.Index(c.Value, ":") == len(c.Value)-1 {
			return nil, &httpErr{http.StatusUnprocessableEntity, "sub-prefix", "a sub prefix must go past its first ':' (" + c.Value + " would take every subject of that kind)"}
		}
		out = append(out, access.FederationClaim{Name: c.Name, Value: c.Value, Prefix: c.Prefix})
	}
	if !slices.ContainsFunc(out, func(c access.FederationClaim) bool { return c.Name == "sub" }) {
		return nil, &httpErr{http.StatusBadRequest, "bad-request", "claims: give a sub rule"}
	}
	return out, nil
}

// compatTarget is the account a compat request is for: the caller, or
// the {u} of the path (system administrator).
func compatTarget(ctx context.Context, c sfc.Conn, other string) (sfc.PublicUser, error) {
	if other == "" {
		return c.OwnCredentials(ctx)
	}
	u, err := c.UserCredentials(ctx, other)
	return access.PublicUserOf(u), err
}

// compatTenants: the given tenants, else (own account) every tenant the
// caller belongs to.
func compatTenants(ctx context.Context, c sfc.Conn, given []string, cluster bool) ([]string, error) {
	tenants := slices.Clone(given)
	if !cluster && len(tenants) == 0 {
		list, err := c.Tenants(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range list {
			if t.Role != "" {
				tenants = append(tenants, t.ID)
			}
		}
		if len(tenants) == 0 {
			return nil, &httpErr{http.StatusUnprocessableEntity, "no-tenant", "you belong to no tenant; give tenants, or cluster as a system administrator"}
		}
	}
	slices.Sort(tenants)
	if len(tenants) == 0 {
		tenants = nil
	}
	return tenants, nil
}

// POST /me/compat-federations and POST /users/{u}/compat-federations →
// {op, credential}.
func (s *Server) handleCompatFederation(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req compatFederationReq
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
	case req.MaxAccessSeconds != 0 && (req.MaxAccessSeconds < 60 || req.MaxAccessSeconds > 86400):
		bad("maxAccessSeconds: 60 to 86400, or 0 for the cluster's access token lifetime")
		return
	case req.Name != "" && !lifecycle.ValidID(req.Name):
		bad("name: lowercase letters, digits and dashes")
		return
	case req.Issuer == "" || req.Audience == "":
		bad("give issuer and audience")
		return
	}
	claims, he := federationClaims(req.Claims)
	if he == nil {
		var keys []access.FederationKey
		if keys, he = federationKeys(req.Keys, req.Kid); he == nil {
			s.compatFederationAdd(w, r, ws, req, other, purposes, &access.FederationRule{Issuer: req.Issuer, Audience: req.Audience, Claims: claims, Keys: keys, MaxAccessSeconds: req.MaxAccessSeconds})
			return
		}
	}
	writeError(w, he.status, he.code, he.msg)
}

func (s *Server) compatFederationAdd(w http.ResponseWriter, r *http.Request, ws *webSession, req compatFederationReq, other string, purposes []string, rule *access.FederationRule) {
	req.Purposes = purposes
	var credential string
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		target, err := compatTarget(ctx, c, other)
		if err != nil {
			return "", nil, 0, "", err
		}
		if target.Revision != req.Expected {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "stale", "the account changed; reload it"}
		}
		tenants, err := compatTenants(ctx, c, req.Tenants, req.Cluster)
		if err != nil {
			return "", nil, 0, "", err
		}
		id := req.Name
		taken := func(id string) bool {
			return slices.ContainsFunc(target.Credentials, func(v access.PublicCredential) bool { return v.ID == id })
		}
		if id == "" {
			for i := 1; id == "" || taken(id); i++ {
				id = fmt.Sprintf("federation-%d", i)
			}
		} else if taken(id) {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "name-taken", "the account already has a credential named " + id}
		}
		cr := access.Credential{ID: id, Method: access.CompatFederation, Enabled: true, Label: req.Label, Purposes: purposes, Tenants: tenants,
			Cluster: req.Cluster, ReadOnly: req.ReadOnly, Federation: rule}
		if req.ExpiresIn != 0 {
			cr.ExpiresAt = time.Now().Unix() + req.ExpiresIn
		}
		credential = id
		return sfc.ActionAddCompatFederation, access.CompatFederationChange{User: target.ID, Credential: cr}, target.Revision, target.Username, nil
	}, nil, func(_ *store.Op) map[string]any {
		if credential == "" {
			return nil
		}
		return map[string]any{"credential": credential}
	})
}

// POST /me/compat-federations/{id}/keys and
// POST /users/{u}/compat-federations/{id}/keys {opId, expected, add?, kid?,
// remove?} → {op}: expected is the rule's revision.
func (s *Server) handleCompatFederationKeys(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string   `json:"opId"`
		Expected uint64   `json:"expected"`
		Add      string   `json:"add,omitempty"`
		Kid      string   `json:"kid,omitempty"`
		Remove   []string `json:"remove,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	other, id := r.PathValue("u"), r.PathValue("id")
	var add []access.FederationKey
	if req.Add != "" {
		var he *httpErr
		if add, he = federationKeys(req.Add, req.Kid); he != nil {
			writeError(w, he.status, he.code, he.msg)
			return
		}
	}
	if len(add)+len(req.Remove) == 0 {
		writeError(w, http.StatusBadRequest, "bad-request", "give add or remove")
		return
	}
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		target, err := compatTarget(ctx, c, other)
		if err != nil {
			return "", nil, 0, "", err
		}
		i := slices.IndexFunc(target.Credentials, func(v access.PublicCredential) bool { return v.ID == id && v.Method == access.CompatFederation })
		if i < 0 {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such federation rule"}
		}
		if target.Credentials[i].Revision != req.Expected {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "stale", "the rule changed; reload it"}
		}
		payload := access.CompatFederationKeys{User: target.ID, Credential: id, Add: add, Remove: req.Remove}
		return sfc.ActionChangeCompatFederationKeys, payload, req.Expected, target.Username, nil
	}, nil, nil)
}
