// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The web's uses of provider accounts (devel/design/provider-accounts.md
// §1): sfcd refuses to remove an account, or turn a feature off, while the
// web has marked it used. A connected DNS domain is one use of its account
// (Ref "dns/<domain>"); the ACME accounts that certificate definitions or
// automatic issuance name carry one use each (Ref "certificates",
// syncACMEUses). Marks are signed by the person making the change.

const acmeUseRef = "certificates"

// providerUse marks (mark) or unmarks one use as the caller. Marking a use
// that is there, or unmarking one that is not, sends nothing; unmarking on
// an account that is gone too. A change that lost a race with another
// account change is tried once more.
func (s *Server) providerUse(ctx context.Context, c sfc.Conn, ws *webSession, mark bool, u control.ProviderUse) error {
	u.Owner = "web"
	action := sfc.ActionUnmarkProviderUse
	if mark {
		action = sfc.ActionMarkProviderUse
	}
	for try := 0; ; try++ {
		reply, err := c.QueryProviderAccounts(ctx, "")
		if err != nil {
			return err
		}
		a, ok := providerAccountOf(reply.Page, u.Account)
		switch {
		case !ok && mark:
			return &httpErr{http.StatusConflict, "provider-missing", "no provider account " + u.Account}
		case !ok:
			return nil
		case mark && !slices.Contains(a.Features, u.Feature):
			return &httpErr{http.StatusConflict, "provider-missing", "the provider account " + u.Account + " has " + u.Feature + " off"}
		case slices.Contains(a.Uses, u) == mark:
			return nil
		}
		raw, _ := json.Marshal(u)
		ch := sfc.Change{Schema: 1, Action: action, Principal: ws.user.ID, Expected: reply.Page.Revision, Payload: raw}
		who, err := c.Whoami(ctx)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(append([]byte(action+"\x00"), raw...))
		o := &store.Op{ID: newOpID(), User: ws.user.ID, Username: ws.user.Username, Action: action, Target: "provider-account/" + u.Account, Digest: hex.EncodeToString(sum[:])}
		if _, err := s.sendStored(ctx, c, o, ch, who.RootFor(action)); err != nil {
			return err
		}
		switch o.State {
		case store.OpApplied:
			return nil
		case store.OpFailed:
			if try == 0 {
				continue
			}
			return &httpErr{http.StatusConflict, "stale", "the provider accounts changed; try again"}
		case store.OpRejected:
			return &httpErr{http.StatusForbidden, "denied", "sfcd refused the change: " + o.ErrorCode}
		}
		return &httpErr{http.StatusServiceUnavailable, "unknown", "sfcd did not answer; operation " + o.ID + " keeps the signed original, read its result"}
	}
}

// dnsUse is the use a connected domain makes of its account.
func dnsUse(account, domain string) control.ProviderUse {
	return control.ProviderUse{Account: account, Feature: control.ProviderDNS, Owner: "web", Ref: "dns/" + domain}
}

// acmeAccountsInUse are the ACME accounts certificate definitions and
// automatic issuance name (extra, when not "", counts too).
func (s *Server) acmeAccountsInUse(extra string) (map[string]bool, error) {
	out := map[string]bool{}
	if extra != "" {
		out[extra] = true
	}
	cs, err := s.opt.Store.ListACMECerts()
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		out[c.Account] = true
	}
	if a, err := s.opt.Store.GetACMEAuto(); err == nil && a.Account != "" {
		out[a.Account] = true
	}
	return out, nil
}

// syncACMEUses makes the web's ACME marks match acmeAccountsInUse(extra):
// marks for accounts now named, unmarks for accounts no longer named.
func (s *Server) syncACMEUses(ctx context.Context, c sfc.Conn, ws *webSession, extra string) error {
	want, err := s.acmeAccountsInUse(extra)
	if err != nil {
		return err
	}
	reply, err := c.QueryProviderAccounts(ctx, control.ProviderACME)
	if err != nil {
		return err
	}
	for _, a := range reply.Page.Accounts {
		u := control.ProviderUse{Account: a.Name, Feature: control.ProviderACME, Owner: "web", Ref: acmeUseRef}
		if has := slices.Contains(a.Uses, u); has != want[a.Name] {
			if err := s.providerUse(ctx, c, ws, want[a.Name], u); err != nil {
				return err
			}
		}
		delete(want, a.Name)
	}
	for name := range want {
		return &httpErr{http.StatusConflict, "provider-missing", "no ACME provider account " + name}
	}
	return nil
}
