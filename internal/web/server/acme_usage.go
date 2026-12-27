// SPDX-License-Identifier: Apache-2.0

package server

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
	"golang.org/x/net/publicsuffix"
)

// acmeWindow is how far back issuances are counted.
const acmeWindow = 7 * 24 * time.Hour

// issuedCert is one certificate a CA issued to this web in the window. An
// authority gives no number to read, so the screens count these.
type issuedCert struct {
	At      time.Time `json:"at"`
	Names   []string  `json:"names"`
	Domains []string  `json:"domains"` // registered domains of Names
	// CA is the vendor ID. A run that did not record it carries the
	// definition's account instead.
	CA      string `json:"ca,omitempty"`
	Account string `json:"account,omitempty"`
}

func certNameSet(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, strings.ToLower(strings.TrimSuffix(n, ".")))
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func issuedDomains(names []string) []string {
	out := []string{}
	for _, n := range names {
		if d, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimPrefix(n, "*.")); err == nil {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// acmeIssued lists the runs whose finalize step is done within the window,
// oldest first. A later failure does not matter: the CA has issued. A run
// with no recorded names takes them from its definition, and is left out
// when there is none.
func (s *Server) acmeIssued(defs []*store.ACMECert) ([]issuedCert, error) {
	since := s.now().Add(-acmeWindow)
	// a run takes minutes, so one started before the window can end inside it
	orders, err := s.opt.Store.ACMEOrdersSince(since.Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	byName := map[string]*store.ACMECert{}
	for _, c := range defs {
		byName[c.Name] = c
	}
	out := []issuedCert{}
	for _, o := range orders {
		var at time.Time
		for _, st := range o.Steps {
			if st.Name == "finalize" && st.State == "done" {
				at = st.At
			}
		}
		if !at.After(since) {
			continue
		}
		ic := issuedCert{At: at, Names: o.Names, CA: o.CA}
		if def := byName[o.Cert]; def != nil {
			if len(ic.Names) == 0 {
				ic.Names = certNameSet(def.Names)
			}
			if ic.CA == "" {
				ic.Account = def.Account
			}
		}
		if len(ic.Names) == 0 || (ic.CA == "" && ic.Account == "") {
			continue
		}
		ic.Domains = issuedDomains(ic.Names)
		out = append(out, ic)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}
