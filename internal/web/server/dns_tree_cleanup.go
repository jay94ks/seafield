// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A connected DNS domain (store.DNSDomain, use mark "dns/<domain>" on its
// provider account) belongs to a top-level domain point of the ingress
// tree. When that point goes away the web drops the connection: first the
// use mark (so the account can be removed again), then the row and its
// managed marks. Records at the provider stay, as with DELETE
// /dns/domains/{domain}.
//
// Two ways in: ingressDomainsRemoved, right after a change this web
// applied (as the person who made it), and dnsTreePoll, the watcher's
// round (as the automation account), which also finds domains removed
// with sfcli or a cleanup the first way could not finish.

// dnsTreeEvery is how often the watcher compares the rows with the tree.
const dnsTreeEvery = 5 * time.Minute

type dnsTreeState struct {
	mu     sync.Mutex
	polled time.Time
}

// treeDomainNames are the domain points of t, pending requests included
// (a row is never dropped for a domain the tree still names).
func treeDomainNames(t tree.Tree) map[string]bool {
	out := map[string]bool{}
	for _, p := range t.Points {
		if p.Kind == tree.PointHost && p.Domain {
			out[strings.ToLower(p.Address.Host)] = true
		}
	}
	return out
}

// dnsDomainsGone cleans up the given domains as ws, those the tree no
// longer names (one may have been added back since).
func (s *Server) dnsDomainsGone(ctx context.Context, ws *webSession, domains []string) {
	want := map[string]bool{}
	for _, d := range domains {
		want[strings.ToLower(strings.TrimSuffix(d, "."))] = true
	}
	s.dnsTreeCleanup(ctx, ws, func(d string) bool { return want[d] })
}

// dnsTreePoll runs one comparison of every row and web DNS use mark with
// the tree, as ws (the watcher's automation session).
func (s *Server) dnsTreePoll(ctx context.Context, ws *webSession) {
	st := &s.dnsTree
	now := s.now()
	st.mu.Lock()
	due := now.Sub(st.polled) >= dnsTreeEvery
	if due {
		st.polled = now
	}
	st.mu.Unlock()
	if due {
		s.dnsTreeCleanup(ctx, ws, nil)
	}
}

// dnsTreeCleanup drops the connections of domains the tree does not name;
// only those pick says yes to when pick is not nil. A failed read changes
// nothing; a failed unmark keeps the row so the next round tries again.
func (s *Server) dnsTreeCleanup(ctx context.Context, ws *webSession, pick func(string) bool) {
	rows, err := s.opt.Store.ListDNSDomains()
	if err != nil {
		s.log.Warn("dns tree cleanup: rows", "err", err)
		return
	}
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		read, err := c.IngressTree(ctx, control.IngressClusterScope)
		if err != nil {
			return err
		}
		reply, err := c.QueryProviderAccounts(ctx, control.ProviderDNS)
		if err != nil {
			return err
		}
		live := treeDomainNames(read.View.Tree)
		gone := func(d string) bool { return !live[d] && (pick == nil || pick(d)) }
		// The marks to drop: those of gone rows, and web marks whose row is
		// already gone (a cleanup that lost its row but not its mark).
		type mark struct{ account, domain string }
		var marks []mark
		for _, r := range rows {
			if gone(r.Domain) {
				marks = append(marks, mark{r.Provider, r.Domain})
			}
		}
		for _, a := range reply.Page.Accounts {
			for _, u := range a.Uses {
				d, ok := strings.CutPrefix(u.Ref, "dns/")
				if !ok || u.Owner != "web" || u.Feature != control.ProviderDNS || !gone(d) {
					continue
				}
				if m := (mark{a.Name, d}); !slices.Contains(marks, m) {
					marks = append(marks, m)
				}
			}
		}
		failed := map[string]bool{}
		for _, m := range marks {
			if err := s.providerUse(ctx, c, ws, false, dnsUse(m.account, m.domain)); err != nil {
				s.log.Warn("dns tree cleanup: unmark", "domain", m.domain, "account", m.account, "err", err)
				failed[m.domain] = true
			}
		}
		for _, r := range rows {
			if !gone(r.Domain) || failed[r.Domain] {
				continue
			}
			if err := s.opt.Store.DeleteDNSDomain(r.Domain); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log.Warn("dns tree cleanup: row", "domain", r.Domain, "err", err)
				continue
			}
			s.audit(ws, "", "dns", "delete-domain", r.Domain, r, nil)
			s.log.Info("dns tree cleanup: domain left the ingress tree", "domain", r.Domain, "user", ws.user.Username)
		}
		return nil
	})
	if err != nil {
		s.log.Warn("dns tree cleanup: read", "err", err)
	}
}
