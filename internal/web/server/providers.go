// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/vps"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// External provider accounts: Hostinger, iwinv and ACME CAs in one place
// (devel/design/provider-accounts.md, screen 설정 › 외부 공급자). The keys
// are sealed by a voter and live only in sfcd; the web never stores them.

type providerVendorView struct {
	ID       string   `json:"id"`
	Features []string `json:"features"`
	// Key is what connecting asks for: "token" (one API token),
	// "key-pair" (access key and secret key) or "acme" (nothing, or an EAB
	// key ID and HMAC key).
	Key string `json:"key"`
}

func providerKeyKind(vendor string) string {
	if control.ProviderACMEVendor(vendor) {
		return "acme"
	}
	if v, ok := vps.Lookup(vendor); ok && v.TokenOnly {
		return "token"
	}
	return "key-pair"
}

func providerVendorViews() []providerVendorView {
	out := []providerVendorView{}
	for _, id := range control.ProviderVendors() {
		f, _ := control.ProviderVendorFeatures(id)
		out = append(out, providerVendorView{ID: id, Features: f, Key: providerKeyKind(id)})
	}
	return out
}

// GET /system/providers?feature= → {revision, accounts, vendors}: the
// accounts (only those with feature on, for the common account picker) and
// what each vendor offers.
func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request, ws *webSession) {
	ctx, cancel := s.callCtx(r)
	defer cancel()
	feature := r.URL.Query().Get("feature")
	if !(control.ProviderAccountsQuery{Feature: feature}).Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "feature: dns, vps-managed, vps-owned or acme")
		return
	}
	var page control.ProviderAccountsPage
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		reply, err := c.QueryProviderAccounts(ctx, feature)
		page = reply.Page
		return err
	})
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	if page.Accounts == nil {
		page.Accounts = []control.ProviderPublicAccount{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": page.Revision, "accounts": camel{page.Accounts}, "vendors": providerVendorViews()})
}

func providerAccountOf(page control.ProviderAccountsPage, name string) (control.ProviderPublicAccount, bool) {
	i := slices.IndexFunc(page.Accounts, func(a control.ProviderPublicAccount) bool { return a.Name == name })
	if i < 0 {
		return control.ProviderPublicAccount{}, false
	}
	return page.Accounts[i], true
}

// providerKeyInput is the key of a connect or rotate-key request. Token is
// the API token of a token vendor; AccessKey and SecretKey the key pair, or
// an ACME account's EAB key ID and HMAC key.
type providerKeyInput struct {
	Token     string `json:"token,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`
}

// providerRequestID is the RequestID of the put-provider-account an opId
// sends: sfcd takes a sealed key only into the write it was sealed for
// (SealedCredential.Request), so the seal and the signed change name it.
func providerRequestID(opID string) string { return "provider-" + opID }

func (k providerKeyInput) credential(vendor, op, account string) (userauth.ProviderCredentialInput, error) {
	in := userauth.ProviderCredentialInput{Request: op, Account: account, Vendor: vendor}
	if len(k.Token) > 256 || len(k.AccessKey) > 256 || len(k.SecretKey) > 256 {
		return in, invalid("token, accessKey and secretKey: at most 256 characters each")
	}
	switch providerKeyKind(vendor) {
	case "token":
		if k.Token == "" || k.AccessKey != "" || k.SecretKey != "" {
			return in, invalid("token: the provider's API token")
		}
		in.AccessKey = []byte(k.Token)
	case "acme":
		if k.Token != "" || (k.AccessKey == "") != (k.SecretKey == "") {
			return in, invalid("accessKey and secretKey: an EAB key ID and HMAC key together, or neither")
		}
		in.AccessKey, in.SecretKey = []byte(k.AccessKey), []byte(k.SecretKey)
	default:
		if k.Token != "" || k.AccessKey == "" || k.SecretKey == "" {
			return in, invalid("accessKey and secretKey: 1..256 characters each")
		}
		in.AccessKey, in.SecretKey = []byte(k.AccessKey), []byte(k.SecretKey)
	}
	return in, nil
}

func providerFeatures(vendor string, fs []string) ([]string, error) {
	out := slices.Clone(fs)
	slices.Sort(out)
	out = slices.Compact(out)
	if !control.ValidProviderFeatures(vendor, out) {
		return nil, invalid("features: what the vendor offers (vps-managed and vps-owned never together)")
	}
	return out, nil
}

func providerExpires(v *int64) (int64, error) {
	if v == nil {
		return 0, nil
	}
	if *v < 0 {
		return 0, invalid("tokenExpires: unix seconds, 0 = not known")
	}
	return *v, nil
}

// POST /system/providers {opId, name, vendor, features, token? | accessKey?,
// secretKey?, tokenExpires?, email?, agreeTos?} → the voter seals the key,
// then put-provider-account. The key is not stored by the web daemon (the
// op digest leaves it out).
func (s *Server) handleProviderAdd(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string   `json:"opId"`
		Name     string   `json:"name"`
		Vendor   string   `json:"vendor"`
		Features []string `json:"features"`
		providerKeyInput
		TokenExpires *int64 `json:"tokenExpires,omitempty"`
		Email        string `json:"email,omitempty"`
		AgreeTOS     bool   `json:"agreeTos,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	body := struct {
		Name, Vendor, Email string
		Features            []string
		TokenExpires        *int64
		AgreeTOS            bool
	}{req.Name, req.Vendor, req.Email, req.Features, req.TokenExpires, req.AgreeTOS}
	s.sharedCreate(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if !vps.ValidAccountName(req.Name) {
			return "", nil, 0, "", invalid("name: 1-32 lower-case letters, digits and hyphens")
		}
		if _, ok := control.ProviderVendorFeatures(req.Vendor); !ok {
			return "", nil, 0, "", invalid("vendor: one of the listed vendors")
		}
		features, err := providerFeatures(req.Vendor, req.Features)
		if err != nil {
			return "", nil, 0, "", err
		}
		expires, err := providerExpires(req.TokenExpires)
		if err != nil {
			return "", nil, 0, "", err
		}
		put := control.ProviderAccountPut{Name: req.Name, Vendor: req.Vendor, Features: features, TokenExpires: expires}
		if control.ProviderACMEVendor(req.Vendor) {
			if !req.AgreeTOS {
				return "", nil, 0, "", invalid("agreeTos: an ACME account needs the CA's terms agreed")
			}
			if len(req.Email) > 254 {
				return "", nil, 0, "", invalid("email: at most 254 characters")
			}
			put.ACME = &control.ProviderACMEInfo{Email: req.Email, EAB: req.AccessKey != "", AgreedAt: time.Now().Unix()}
		} else if req.Email != "" || req.AgreeTOS {
			return "", nil, 0, "", invalid("email and agreeTos are for ACME accounts")
		}
		in, err := req.providerKeyInput.credential(req.Vendor, providerRequestID(req.OpID), req.Name)
		if err != nil {
			return "", nil, 0, "", err
		}
		if slices.Contains(features, control.ProviderDNS) {
			if err := s.checkDNSFeature(ctx, &put, req.Name, string(in.AccessKey), req.TokenExpires == nil); err != nil {
				return "", nil, 0, "", err
			}
		}
		reply, err := c.QueryProviderAccounts(ctx, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		if _, ok := providerAccountOf(reply.Page, req.Name); ok {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "exists", "the account already exists; replace its key instead"}
		}
		if len(reply.Page.Accounts) >= control.MaxProviderAccounts {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "limit", "at most 32 provider accounts"}
		}
		in.Revision, in.RevisionKnown = reply.Page.Revision, true
		sealed, err := c.SealProviderCredential(ctx, in)
		if err != nil {
			return "", nil, 0, "", err
		}
		put.Credential = &sealed
		return sfc.ActionPutProviderAccount, requestPayload{put, in.Request}, reply.Page.Revision, "provider-account/" + req.Name, nil
	})
}

// POST /system/providers/{name}/rotate-key {opId, token? | accessKey?,
// secretKey?, tokenExpires?, expected?} → a new sealed key. Keys the web
// borrowed are dropped; a VPS account gets a new SSH key to register again;
// an ACME account is registered with the CA again.
func (s *Server) handleProviderRotate(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID string `json:"opId"`
		providerKeyInput
		TokenExpires *int64 `json:"tokenExpires,omitempty"`
		Expected     uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	body := struct {
		TokenExpires *int64
		Expected     uint64
	}{req.TokenExpires, req.Expected}
	s.sharedCreate(w, r, ws, req.OpID, body, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		reply, err := c.QueryProviderAccounts(ctx, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		old, ok := providerAccountOf(reply.Page, name)
		if !ok {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such account"}
		}
		in, err := req.providerKeyInput.credential(old.Vendor, providerRequestID(req.OpID), name)
		if err != nil {
			return "", nil, 0, "", err
		}
		put := control.ProviderAccountPut{Name: name, Vendor: old.Vendor, Features: old.Features, TokenExpires: old.TokenExpires}
		if req.TokenExpires != nil {
			if put.TokenExpires, err = providerExpires(req.TokenExpires); err != nil {
				return "", nil, 0, "", err
			}
		}
		if slices.Contains(old.Features, control.ProviderDNS) {
			if err := s.checkDNSFeature(ctx, &put, name, string(in.AccessKey), req.TokenExpires == nil); err != nil {
				return "", nil, 0, "", err
			}
		}
		if old.ACME != nil {
			v := *old.ACME
			v.AccountURL, v.EAB = "", req.AccessKey != ""
			put.ACME = &v
		}
		in.Revision, in.RevisionKnown = expectedOr(req.Expected, reply.Page.Revision), true
		sealed, err := c.SealProviderCredential(ctx, in)
		if err != nil {
			return "", nil, 0, "", err
		}
		put.Credential = &sealed
		return sfc.ActionPutProviderAccount, requestPayload{put, in.Request}, expectedOr(req.Expected, reply.Page.Revision), "provider-account/" + name, nil
	})
}

// PATCH /system/providers/{name} {opId, features?, tokenExpires?, expected?}
// → put-provider-account without a key. A feature something still uses
// cannot be turned off (409 in-use).
func (s *Server) handleProviderSet(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID         string   `json:"opId"`
		Features     []string `json:"features,omitempty"`
		TokenExpires *int64   `json:"tokenExpires,omitempty"`
		Expected     uint64   `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		if req.Features == nil && req.TokenExpires == nil {
			return "", nil, 0, "", invalid("nothing to change")
		}
		reply, err := c.QueryProviderAccounts(ctx, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		old, ok := providerAccountOf(reply.Page, name)
		if !ok {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such account"}
		}
		put := control.ProviderAccountPut{Name: name, Vendor: old.Vendor, Features: old.Features, TokenExpires: old.TokenExpires, ACME: old.ACME}
		if req.Features != nil {
			if put.Features, err = providerFeatures(old.Vendor, req.Features); err != nil {
				return "", nil, 0, "", err
			}
			for _, u := range old.Uses {
				if !slices.Contains(put.Features, u.Feature) {
					return "", nil, 0, "", &httpErr{http.StatusConflict, "in-use", "the web still uses " + u.Feature + " of this account (" + u.Ref + ")"}
				}
			}
			if err := providerServersInUse(ctx, c, old, put.Features); err != nil {
				return "", nil, 0, "", err
			}
		}
		if req.TokenExpires != nil {
			if put.TokenExpires, err = providerExpires(req.TokenExpires); err != nil {
				return "", nil, 0, "", err
			}
		}
		if slices.Equal(put.Features, old.Features) && put.TokenExpires == old.TokenExpires {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "unchanged", "the account already has these values"}
		}
		return sfc.ActionPutProviderAccount, put, expectedOr(req.Expected, reply.Page.Revision), "provider-account/" + name, nil
	})
}

// DELETE /system/providers/{name} {opId, expected?} →
// remove-provider-account (409 in-use while a VPS server, an owned VPS, a
// DNS domain or a certificate uses it; sfcd checks the servers).
func (s *Server) handleProviderRemove(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string `json:"opId"`
		Expected uint64 `json:"expected,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		reply, err := c.QueryProviderAccounts(ctx, "")
		if err != nil {
			return "", nil, 0, "", err
		}
		old, ok := providerAccountOf(reply.Page, name)
		if !ok {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such account"}
		}
		if len(old.Uses) != 0 {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "in-use", "the web still uses this account (" + old.Uses[0].Ref + ")"}
		}
		if err := providerServersInUse(ctx, c, old, nil); err != nil {
			return "", nil, 0, "", err
		}
		return sfc.ActionRemoveProviderAccount, control.ProviderAccountSelection{Name: name}, expectedOr(req.Expected, reply.Page.Revision), "provider-account/" + name, nil
	})
}

// checkDNSFeature checks a token for the dns feature before it is sealed
// (§3: the web checks DNS, sfcd has no DNS adapter) and, with fill, takes
// the provider's token expiry into put.
func (s *Server) checkDNSFeature(ctx context.Context, put *control.ProviderAccountPut, account, token string, fill bool) error {
	exp, err := s.checkDNSToken(ctx, account, put.Vendor, token)
	if err != nil {
		return err
	}
	if fill && !exp.IsZero() {
		put.TokenExpires = exp.Unix()
	}
	return nil
}

// providerServersInUse refuses (409 in-use) turning off a VPS feature of a,
// or removing it (keep nil), while VPS servers or owned VPS use it.
func providerServersInUse(ctx context.Context, c sfc.Conn, a control.ProviderPublicAccount, keep []string) error {
	off := func(f string) bool { return slices.Contains(a.Features, f) && !slices.Contains(keep, f) }
	if off(control.ProviderVPSManaged) {
		page, err := c.QueryVPS(ctx)
		if err != nil {
			return err
		}
		if countVPS(page, a.Name) > 0 {
			return &httpErr{http.StatusConflict, "in-use", "VPS servers of this account remain; delete them first"}
		}
	}
	if off(control.ProviderVPSOwned) {
		reply, err := c.QueryOwnedVPS(ctx, false)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(reply.Page.Servers, func(v control.OwnedVPS) bool { return v.Account == a.Name }) {
			return &httpErr{http.StatusConflict, "in-use", "nodes of this account are attached; detach them first"}
		}
	}
	return nil
}
