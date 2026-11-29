// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Provider token expiry notices (devel/design/provider-accounts.md §5):
// 14, 3 and 1 days before a provider account's TokenExpires, the person who
// connected the account is told, the same way as owned VPS subscription
// notices (owned_vps_warn.go). sfcd only records the expiry.

// providerWarnPoll runs one round as ws (the watcher's automation session),
// at most once an hour.
func (s *Server) providerWarnPoll(ctx context.Context, ws *webSession) {
	now := s.now()
	s.vpsDNS.mu.Lock()
	due := now.Sub(s.vpsDNS.providerWarned) >= ownedWarnEvery
	if due {
		s.vpsDNS.providerWarned = now
	}
	s.vpsDNS.mu.Unlock()
	if !due {
		return
	}
	var page control.ProviderAccountsPage
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		reply, err := c.QueryProviderAccounts(ctx, "")
		page = reply.Page
		return err
	}); err != nil {
		return // the next round tries again
	}
	s.providerWarn(now, page.Accounts)
}

func (s *Server) providerWarn(now time.Time, accounts []control.ProviderPublicAccount) {
	byName := map[string]control.ProviderPublicAccount{}
	for _, a := range accounts {
		byName[a.Name] = a
	}
	if warns, err := s.opt.Store.ListProviderTokenWarns(); err == nil {
		for _, w := range warns {
			if _, ok := byName[w.Account]; !ok {
				_ = s.opt.Store.DeleteProviderTokenWarn(w.Account)
			}
		}
	}
	for _, a := range accounts {
		if a.TokenExpires == 0 || a.AddedBy == "" {
			continue
		}
		days := ownedWarnDue(time.Unix(a.TokenExpires, 0).Sub(now))
		if days == 0 {
			continue
		}
		w, err := s.opt.Store.GetProviderTokenWarn(a.Name)
		if err == nil && w.ExpiresAt == a.TokenExpires && w.Days <= days {
			continue // already told at this threshold or a nearer one
		}
		if err := s.opt.Store.PutProviderTokenWarn(&store.ProviderTokenWarn{Account: a.Name, ExpiresAt: a.TokenExpires, Days: days}); err != nil {
			s.log.Error("provider token: notice state", "err", err)
			continue
		}
		end := time.Unix(a.TokenExpires, 0).UTC().Format("2006-01-02")
		s.notify(&store.Notification{User: a.AddedBy, Kind: NotifyProviderToken, Severity: "warning", Action: true,
			Text: notice("provider-token", map[string]string{"account": a.Name, "vendor": a.Vendor, "days": strconv.Itoa(days), "end": end}, "provider-token.body"),
			Link: "/system/providers"})
	}
}
