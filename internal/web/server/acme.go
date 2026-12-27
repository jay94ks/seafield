// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/acme"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/provlog"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Certificate automation (UI-57~59, devel/design/web-acme-plan.md). ACME
// and DNS-01 run here; the issued chain and the new private key go to the
// cluster certificate store as a put-certificate signed by the
// session of the user who started the order (acmestore.go), and the key is
// then dropped. The web app keeps only public data.

var certNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// acmeRunner keeps orders running in the background (an order outlives the
// request that started it).
type acmeRunner struct {
	mu      sync.Mutex
	running map[string]bool // cert name → an order is running
	wg      sync.WaitGroup
	// storeRetry overrides acmeStoreRetry (tests).
	storeRetry []time.Duration
}

// WaitOrders waits for background certificate orders (tests, shutdown).
func (s *Server) WaitOrders() { s.acme.wg.Wait() }

func pemChain(s string) [][]byte {
	var out [][]byte
	rest := []byte(s)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			return out
		}
		if b.Type == "CERTIFICATE" {
			out = append(out, b.Bytes)
		}
	}
}

// acmeAccount is the ACME provider account an order runs with.
type acmeAccount struct {
	Name, URL string
}

// acmeAccountFailure is the preflight code when the order's account could
// not be opened: the borrow-key cases get the codes (and the settings
// pointer) the provider-key answers use, so the screen says what to set up.
func acmeAccountFailure(err error) string {
	var me *sfc.Error
	switch {
	case errors.Is(err, errBorrowMissing), errors.Is(err, errAutomationMissing):
		return "borrow-key-missing"
	case errors.As(err, &me) && me.Code == sfc.CodeDenied:
		return "borrow-denied"
	}
	return "account"
}

// acmeOpen borrows the account key of provider account name and opens its
// CA (the account's vendor). An account the CA does not know yet (a new
// or replaced key) is registered now with its e-mail and EAB, and the URL
// is written back with put-provider-account signed by signer (nil: the
// web automation account).
func (s *Server) acmeOpen(ctx context.Context, name string, signer *webSession) (acmeAccount, acme.CA, crypto.Signer, error) {
	pub, k, err := s.providerKey(ctx, name, control.ProviderACME, "")
	if err != nil {
		return acmeAccount{}, nil, nil, fmt.Errorf("account %s: %w", name, err)
	}
	defer k.Clear()
	ca, err := s.opt.ACME.Get(pub.Vendor)
	if err != nil {
		return acmeAccount{}, nil, nil, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(k.AccountKey)
	if err != nil {
		return acmeAccount{}, nil, nil, fmt.Errorf("account %s key: %w", name, err)
	}
	key, ok := parsed.(crypto.Signer)
	if !ok {
		return acmeAccount{}, nil, nil, fmt.Errorf("account %s key: not a signing key", name)
	}
	out := acmeAccount{Name: name}
	if pub.ACME != nil {
		out.URL = pub.ACME.AccountURL
	}
	if out.URL != "" {
		return out, ca, key, nil
	}
	var eab *acme.EAB
	if len(k.AccessKey) > 0 {
		hmac, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(string(k.SecretKey), "="))
		if err != nil {
			return acmeAccount{}, nil, nil, fmt.Errorf("account %s: the EAB HMAC key is not base64url", name)
		}
		eab = &acme.EAB{KeyID: string(k.AccessKey), HMAC: hmac}
	} else if ca.Info().NeedsEAB {
		return acmeAccount{}, nil, nil, fmt.Errorf("account %s: %s needs an external account binding; replace the key with its key ID and HMAC", name, ca.Info().Name)
	}
	email := ""
	if pub.ACME != nil {
		email = pub.ACME.Email
	}
	if out.URL, err = ca.Register(ctx, key, email, eab); err != nil {
		return acmeAccount{}, nil, nil, fmt.Errorf("register at %s: %w", ca.Info().Name, err)
	}
	if err := s.acmePutURL(ctx, signer, name, out.URL); err != nil {
		// the order still runs; the next one registers again (the CA
		// answers the same account for the same key)
		s.log.Warn("acme: account URL not recorded", "account", name, "err", err)
	}
	return out, ca, key, nil
}

// acmePutURL records url as the CA account URL of provider account name.
func (s *Server) acmePutURL(ctx context.Context, signer *webSession, name, url string) error {
	if signer == nil {
		as, err := s.automationLogin(ctx, "acme-register")
		if err != nil {
			return err
		}
		defer as.conn.Close()
		signer = as
	}
	return signer.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		reply, err := c.QueryProviderAccounts(ctx, control.ProviderACME)
		if err != nil {
			return err
		}
		a, ok := providerAccountOf(reply.Page, name)
		if !ok || a.ACME == nil {
			return errProviderMissing
		}
		if a.ACME.AccountURL == url {
			return nil
		}
		info := *a.ACME
		info.AccountURL = url
		put := control.ProviderAccountPut{Name: a.Name, Vendor: a.Vendor, Features: a.Features, TokenExpires: a.TokenExpires, ACME: &info}
		raw, _ := json.Marshal(put)
		ch := sfc.Change{Schema: 1, Action: sfc.ActionPutProviderAccount, Principal: signer.user.ID, Expected: reply.Page.Revision, Payload: raw}
		who, err := c.Whoami(ctx)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(append([]byte(sfc.ActionPutProviderAccount+"\x00"), raw...))
		o := &store.Op{ID: newOpID(), User: signer.user.ID, Username: signer.user.Username, Action: sfc.ActionPutProviderAccount, Target: "provider-account/" + name, Digest: hex.EncodeToString(sum[:])}
		if _, err := s.sendStored(ctx, c, o, ch, who.RootFor(sfc.ActionPutProviderAccount)); err != nil {
			return err
		}
		if o.State != store.OpApplied {
			return fmt.Errorf("put-provider-account %s: %s %s", o.ID, o.State, o.ErrorCode)
		}
		return nil
	})
}

// dnsDomainFor finds the connected domain that holds fqdn and returns it
// with fqdn's name relative to it.
func (s *Server) dnsDomainFor(fqdn string) (*store.DNSDomain, string, error) {
	ds, err := s.opt.Store.ListDNSDomains()
	if err != nil {
		return nil, "", err
	}
	var best *store.DNSDomain
	for _, d := range ds {
		if (fqdn == d.Domain || strings.HasSuffix(fqdn, "."+d.Domain)) && (best == nil || len(d.Domain) > len(best.Domain)) {
			best = d
		}
	}
	if best == nil {
		return nil, "", fmt.Errorf("%s is not under a connected external domain", fqdn)
	}
	rel := "@"
	if fqdn != best.Domain {
		rel = strings.TrimSuffix(fqdn, "."+best.Domain)
	}
	return best, rel, nil
}

// dnsFor is dnsDomainFor with the domain's provider opened (a borrowed
// token).
func (s *Server) dnsFor(ctx context.Context, fqdn string) (*store.DNSDomain, dns.Provider, string, error) {
	best, rel, err := s.dnsDomainFor(fqdn)
	if err != nil {
		return nil, nil, "", err
	}
	p, err := s.dnsRow(best.Provider)
	if err != nil {
		return nil, nil, "", err
	}
	prov, err := s.openDNS(ctx, p, "dns-change")
	if err != nil {
		return nil, nil, "", fmt.Errorf("DNS provider %s: %w", p.ID, err)
	}
	return best, prov, rel, nil
}

// TXTLookup reads TXT values at fqdn through the DNS provider of its
// domain. The fake CA validates with it; the propagation check uses it too.
func (s *Server) TXTLookup(ctx context.Context, fqdn string) ([]string, error) {
	d, prov, rel, err := s.dnsFor(ctx, fqdn)
	if err != nil {
		return nil, err
	}
	z, err := prov.GetZone(ctx, d.Domain)
	if err != nil {
		return nil, err
	}
	var out []string
	if set := z.Find(dns.Key{Name: rel, Type: "TXT"}); set != nil {
		for _, r := range set.Records {
			out = append(out, r.Content)
		}
	}
	return out, nil
}

// caaAllows checks the CAA records at the apex of fqdn's domain.
func caaAllows(z dns.Zone, issuer string) bool {
	set := z.Find(dns.Key{Name: "@", Type: "CAA"})
	if set == nil {
		return true
	}
	any := false
	for _, r := range set.Records {
		f := strings.Fields(r.Content)
		if len(f) >= 3 && (f[1] == "issue" || f[1] == "issuewild") {
			any = true
			if strings.Trim(f[2], `"`) == issuer {
				return true
			}
		}
	}
	return !any
}

type txtSet struct {
	domain *store.DNSDomain
	prov   dns.Provider
	rel    string
	fqdn   string
	values []string
}

// runOrder issues (or renews) cert. It runs to the end on its own context;
// every step is stored as it finishes.
func (s *Server) runOrder(ctx context.Context, c *store.ACMECert, o *store.ACMEOrder, ws *webSession) {
	step := func(name, state, detail string) {
		lvl := provlog.Info
		if state == "failed" {
			lvl = provlog.Error
		}
		s.opt.ProviderLog.Add(provlog.Entry{Provider: "acme:order", Op: "step:" + name, Level: lvl, Msg: state, Error: provlog.Scrub(detail),
			Attrs: map[string]string{"cert": c.Name, "order": o.ID, "names": strings.Join(c.Names, ",")}})
		o.Steps = append(o.Steps, store.ACMEStep{Name: name, State: state, At: s.now(), Detail: detail})
		o.UpdatedAt = s.now()
		_ = s.opt.Store.PutACMEOrder(o)
	}
	var sets []*txtSet
	fail := func(name, code string, err error) {
		step(name, "failed", err.Error())
		o.State, o.ErrorCode = "failed", code
		o.OrphanTXT = s.acmeCleanup(ctx, sets, c.Name)
		if len(o.OrphanTXT) > 0 {
			step("cleanup", "failed", "TXT records left: "+strings.Join(o.OrphanTXT, ", "))
		}
		o.UpdatedAt = s.now()
		_ = s.opt.Store.PutACMEOrder(o)
		s.acmeAfterFailure(c, o)
	}

	// HTTP-01 names must lie under a registered cluster domain: ingress
	// forwards the challenge path only for those hosts. Checked before
	// the CA is asked, so a miss does not spend its rate limit.
	var domains []string
	var responder bool
	var domErr error
	if ws == nil {
		// put-certificate is signed by a sfcd session. Automatic renewal
		// signs as the web's automation account; check it can
		// log in before asking the CA for a certificate whose key would be
		// lost. The store step logs in again (sfcd closes idle
		// connections long before propagation ends).
		as, err := s.automationLogin(ctx, "acme-renew")
		if err != nil {
			fail("preflight", "renew-account", errors.New("automatic renewal signs as the web automation account, which could not log in: "+automationErrorCode(err)))
			return
		}
		domains, domErr = s.orderDomains(ctx, as)
		if domErr == nil {
			responder, domErr = acmeResponderSet(ctx, as)
		}
		as.conn.Close()
	} else {
		domains, domErr = s.orderDomains(ctx, ws)
		if domErr == nil {
			responder, domErr = acmeResponderSet(ctx, ws)
		}
	}
	acct, ca, key, err := s.acmeOpen(ctx, c.Account, ws)
	if err != nil {
		fail("preflight", acmeAccountFailure(err), err)
		return
	}
	info := ca.Info()
	o.CA = info.ID
	kt := ""
	for _, t := range c.KeyTypes {
		if slices.Contains(info.KeyTypes, acme.KeyType(t)) {
			kt = t
			break
		}
	}
	if kt == "" {
		fail("preflight", "key-type", fmt.Errorf("%s supports none of %v", info.Name, c.KeyTypes))
		return
	}
	if kt != c.KeyTypes[0] {
		s.notify(&store.Notification{User: c.OwnerID, Kind: NotifyCertificate, Severity: "warning", Text: notice("cert-key-type", map[string]string{"name": c.Name, "from": string(c.KeyTypes[0]), "to": string(kt)}, "cert-key-type.body"),
			Link: "/certificates/" + c.Name})
	}
	o.KeyType = kt
	// each name gets DNS-01 through its connected domain's provider (whose
	// CAA must allow the CA), or HTTP-01 through the web responder when it
	// is not under a connected domain and is not a wildcard
	byTXT := map[string]*txtSet{}
	method := map[string]string{}
	for _, n := range c.Names {
		m, err := s.acmeMethodFor(n, c.Methods[n])
		if err != nil {
			fail("preflight", "no-domain", err)
			return
		}
		method[n] = m
		if m == acme.HTTP01 && domErr == nil && !slices.ContainsFunc(domains, func(d string) bool { return certstore.DomainCovers(d, n) }) {
			fail("preflight", "not-registered", fmt.Errorf("%s is not under a registered cluster domain (sfcli ingress domain add); ingress forwards HTTP-01 only for those hosts", n))
			return
		}
		if m == acme.HTTP01 && domErr == nil && !responder {
			fail("preflight", "no-responder", fmt.Errorf("%s uses HTTP-01, but the cluster has no HTTP-01 responder address (sfcli domain acme-responder set, or start the web with -acme-advertise); ingress has nowhere to send the CA's request", n))
			return
		}
		if m == acme.HTTP01 && domErr != nil {
			s.log.Warn("acme: cluster domain list not readable; HTTP-01 name not checked", "cert", c.Name, "name", n, "err", domErr)
		}
		fq := acme.ChallengeName(n)
		if m != acme.DNS01 || byTXT[fq] != nil {
			continue
		}
		d, prov, rel, err := s.dnsFor(ctx, fq)
		if err != nil {
			fail("preflight", "no-domain", err)
			return
		}
		z, err := prov.GetZone(ctx, d.Domain)
		if err != nil {
			fail("preflight", "dns-"+string(dns.KindOf(err)), err)
			return
		}
		if !caaAllows(z, info.CAA) {
			fail("preflight", "caa-blocked", fmt.Errorf("CAA of %s does not allow %s; add a CAA issue record for it", d.Domain, info.CAA))
			return
		}
		byTXT[fq] = &txtSet{domain: d, prov: prov, rel: rel, fqdn: fq}
	}
	// HTTP-01 names get their challenge place in the ingress tree first.
	var http01 []string
	for _, n := range c.Names {
		if method[n] == acme.HTTP01 {
			http01 = append(http01, n)
		}
	}
	if len(http01) > 0 {
		if err := s.acmeReserveFor(ctx, ws, true, http01); err != nil {
			fail("preflight", "acme-reserve", err)
			return
		}
		if c.AutoIssued == nil {
			// Issued by hand: the place is held only while the order runs.
			defer func() {
				if err := s.acmeReserveFor(context.WithoutCancel(ctx), ws, false, http01); err != nil {
					s.log.Warn("acme: release HTTP-01 place", "cert", c.Name, "err", err)
				}
			}()
		}
	}
	step("preflight", "done", "")

	ord, err := ca.NewOrder(ctx, key, acct.URL, c.Names, func(n string) string { return method[n] })
	if err != nil {
		fail("order", "ca-order", err)
		return
	}
	step("order", "done", ord.URL)

	var httpTokens []string
	defer func() {
		for _, tok := range httpTokens {
			s.acmeHTTP.remove(tok)
		}
	}()
	for _, ch := range ord.Challenges {
		if ch.Type == acme.HTTP01 {
			s.acmeHTTP.add(ch.Name, ch.Token, ch.KeyAuth)
			httpTokens = append(httpTokens, ch.Token)
			continue
		}
		t := byTXT[ch.TXTName]
		if t == nil {
			fail("txt", "internal", fmt.Errorf("challenge for unexpected name %s", ch.TXTName))
			return
		}
		if !slices.Contains(t.values, ch.TXTValue) {
			t.values = append(t.values, ch.TXTValue)
		}
	}
	for _, t := range byTXT {
		if len(t.values) == 0 {
			// every name under it still has a valid authorization at the
			// CA from an earlier order: no challenge, nothing to write (an
			// empty set is refused by providers, Hostinger 422)
			continue
		}
		sets = append(sets, t)
		recs := make([]dns.Record, len(t.values))
		for i, v := range t.values {
			recs[i] = dns.Record{Content: v}
		}
		up := dns.RRSet{Name: t.rel, Type: "TXT", TTL: max(60, t.prov.Capabilities().MinTTL), Records: recs}
		if _, err := t.prov.Apply(ctx, t.domain.Domain, dns.ChangeSet{Upsert: []dns.RRSet{up}}); err != nil {
			fail("txt", "dns-"+string(dns.KindOf(err)), err)
			return
		}
		_ = s.opt.Store.ApplyDNSManaged(t.domain.Domain, []*store.DNSManaged{{Domain: t.domain.Domain, Name: t.rel, Type: "TXT", App: "acme:" + c.Name,
			By: o.By, Fingerprint: dns.Fingerprint(&up), At: s.now()}}, nil)
	}
	if len(sets) == 0 {
		// HTTP-01 only, or the DNS-01 names are still authorized: nothing
		// to write in DNS or to wait for.
		step("txt", "skipped", fmt.Sprintf("no DNS-01 challenge: %d HTTP-01 tokens, %d names still authorized", len(httpTokens), len(c.Names)-len(ord.Challenges)))
	} else {
		step("txt", "done", fmt.Sprintf("%d TXT record sets, %d HTTP-01 tokens", len(sets), len(httpTokens)))
	}

	// propagation: wait until the provider holds every value and every
	// authoritative name server of the domain answers it (the CA asks
	// those, not the provider API)
	deadline := s.now().Add(s.acmePropagation())
	lastLog := time.Time{}
	asked := map[string][]string{} // fqdn → the name servers that answered
	for {
		missing := ""
		for _, t := range sets {
			vals, err := s.TXTLookup(ctx, t.fqdn)
			if err != nil {
				missing = t.fqdn + " (provider): " + err.Error()
				break
			}
			for _, v := range t.values {
				if !slices.Contains(vals, v) {
					missing = t.fqdn + " (provider)"
				}
			}
			if missing != "" {
				break
			}
			m, servers := s.acmeAuthoritative(ctx, t)
			if m != "" {
				missing = m
				break
			}
			asked[t.fqdn] = servers
		}
		if missing == "" {
			break
		}
		if s.now().Sub(lastLog) >= 30*time.Second {
			lastLog = s.now()
			s.opt.ProviderLog.Add(provlog.Entry{Provider: "acme:" + info.ID, Conn: acct.URL, Op: "Propagation", Msg: "TXT not visible yet", Attrs: map[string]string{"cert": c.Name, "missing": missing}})
		}
		if !s.now().Before(deadline) || ctx.Err() != nil {
			fail("propagation", "propagation", fmt.Errorf("TXT not visible: %s", missing))
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	if len(sets) == 0 {
		step("propagation", "skipped", "")
	} else {
		for _, t := range sets {
			s.opt.ProviderLog.Add(provlog.Entry{Provider: "acme:" + info.ID, Conn: acct.URL, Op: "Propagation", Msg: "TXT seen at every authoritative name server",
				Attrs: map[string]string{"cert": c.Name, "name": t.fqdn, "nameservers": strings.Join(asked[t.fqdn], ",")}})
		}
		step("propagation", "done", "")
	}

	if err := ca.Validate(ctx, key, acct.URL, ord); err != nil {
		fail("validate", "ca-validate", err)
		return
	}
	step("validate", "done", "")

	certKey, err := acme.NewKey(acme.KeyType(kt))
	if err != nil {
		fail("finalize", "internal", err)
		return
	}
	csr, err := acme.CSR(certKey, c.Names)
	if err != nil {
		fail("finalize", "internal", err)
		return
	}
	chain, err := ca.Finalize(ctx, key, acct.URL, ord, csr)
	if err != nil {
		fail("finalize", "ca-finalize", err)
		return
	}
	ci, err := acme.Inspect(chain, acme.KeyType(kt))
	if err != nil {
		fail("finalize", "ca-finalize", err)
		return
	}
	o.Fingerprint = ci.Fingerprint
	step("finalize", "done", ci.Fingerprint)

	// the private key goes to the certificate store and nowhere else
	keyPEM, err := acme.KeyPEM(certKey)
	certKey = nil
	if err != nil {
		fail("store", "internal", err)
		return
	}
	defer clear(keyPEM)
	o.StoreOp = acmeStoreOpID(o.ID)
	signer := ws
	if signer == nil {
		as, err := s.automationLogin(ctx, "acme-renew")
		if err != nil {
			fail("store", "renew-account", errors.New("the web automation account could not log in: "+automationErrorCode(err)))
			return
		}
		defer as.conn.Close()
		signer = as
	}
	id, code, err := s.acmeStore(ctx, signer, o.ID, acme.ChainPEM(chain), keyPEM)
	clear(keyPEM)
	if err != nil {
		fail("store", code, err)
		return
	}
	step("store", "done", id)

	o.OrphanTXT = s.acmeCleanup(ctx, sets, c.Name)
	switch {
	case len(o.OrphanTXT) > 0:
		step("cleanup", "failed", "TXT records left: "+strings.Join(o.OrphanTXT, ", "))
	case len(sets) == 0:
		step("cleanup", "skipped", "")
	default:
		step("cleanup", "done", "")
	}

	// public state of the definition
	if cur, err := s.opt.Store.GetACMECert(c.Name); err == nil {
		c = cur
	}
	c.Fingerprint, c.KeyType, c.Issuer, c.NotBefore, c.NotAfter = id, kt, ci.Issuer, ci.NotBefore, ci.NotAfter
	c.ChainPEM = string(acme.ChainPEM(chain))
	c.NextRenew = acme.RenewAt(ci.NotBefore, ci.NotAfter)
	c.NextTry, c.Failures, c.Warned, c.LastOrder = time.Time{}, 0, 0, o.ID
	_ = s.opt.Store.PutACMECert(c)
	o.State = "done"
	o.UpdatedAt = s.now()
	_ = s.opt.Store.PutACMEOrder(o)
}

// acmeCleanup removes the challenge TXT sets and returns those it could not
// remove.
func (s *Server) acmeCleanup(ctx context.Context, sets []*txtSet, cert string) []string {
	var left []string
	for _, t := range sets {
		if _, err := t.prov.Apply(ctx, t.domain.Domain, dns.ChangeSet{Delete: []dns.Key{{Name: t.rel, Type: "TXT"}}}); err != nil && dns.KindOf(err) != dns.NotFound {
			left = append(left, t.fqdn)
			continue
		}
		_ = s.opt.Store.ApplyDNSManaged(t.domain.Domain, nil, [][2]string{{t.rel, "TXT"}})
	}
	return left
}

// acmeAfterFailure schedules the next renewal try (1 h, 6 h, then daily) and
// tells the owner.
func (s *Server) acmeAfterFailure(c *store.ACMECert, o *store.ACMEOrder) {
	cur, err := s.opt.Store.GetACMECert(c.Name)
	if err != nil {
		return
	}
	// Failures and NextTry are the automatic renewal's retry state: an
	// order someone started by hand (a first issue or an early renewal)
	// only becomes the last order.
	cur.LastOrder = o.ID
	if o.Auto && cur.AutoRenew {
		cur.Failures++
		back := []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour}[min(cur.Failures, 3)-1]
		cur.NextTry = s.now().Add(back)
	}
	_ = s.opt.Store.PutACMECert(cur)
	who := o.UserID
	if who == "" {
		who = cur.OwnerID
	}
	s.notify(&store.Notification{User: who, Kind: NotifyCertificate, Severity: "error", Text: notice("cert-issue-failed", map[string]string{"name": c.Name, "code": o.ErrorCode}, bodyIf(o.ErrorCode != "", "op-failed.code")...),
		Link: "/certificates/" + c.Name})
}

func (s *Server) acmePropagation() time.Duration {
	if s.opt.ACMEPropagation > 0 {
		return s.opt.ACMEPropagation
	}
	return 10 * time.Minute
}

// startOrder begins an order unless one is running for the certificate.
func (s *Server) startOrder(c *store.ACMECert, id string, ws *webSession) (*store.ACMEOrder, error) {
	s.acme.mu.Lock()
	if s.acme.running == nil {
		s.acme.running = map[string]bool{}
	}
	if s.acme.running[c.Name] {
		s.acme.mu.Unlock()
		return nil, errOrderRunning
	}
	s.acme.running[c.Name] = true
	s.acme.mu.Unlock()
	o := &store.ACMEOrder{ID: id, Cert: c.Name, At: s.now(), State: "running", Steps: []store.ACMEStep{}, UpdatedAt: s.now(), Auto: ws == nil, By: "자동 갱신", Names: certNameSet(c.Names)}
	if ws != nil {
		o.By, o.UserID = ws.user.Username, ws.user.ID
	}
	if err := s.opt.Store.PutACMEOrder(o); err != nil {
		s.acmeDone(c.Name)
		return nil, err
	}
	// the caller gets a copy: the running order is changed by its goroutine
	snap := *o
	snap.Steps = slices.Clone(o.Steps)
	s.acme.wg.Add(1)
	go func() {
		defer s.acme.wg.Done()
		defer s.acmeDone(c.Name)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		s.runOrder(ctx, c, o, ws)
	}()
	return &snap, nil
}

var errOrderRunning = errors.New("an order is already running for this certificate")

func (s *Server) acmeDone(name string) {
	s.acme.mu.Lock()
	delete(s.acme.running, name)
	s.acme.mu.Unlock()
}

// acmeTick renews due certificates and warns about expiring ones. It runs
// from Run (hourly).
func (s *Server) acmeTick() {
	cs, err := s.opt.Store.ListACMECerts()
	if err != nil {
		return
	}
	now := s.now()
	lost := s.lostCertNames(cs)
	for _, c := range cs {
		if c.NotAfter.IsZero() {
			continue
		}
		if c.AutoRenew && now.Before(c.NextRenew) {
			// The cluster lost this certificate's key in a force removal:
			// issue it again now instead of waiting for the renewal date,
			// once for each lost record.
			if ids := lost(c.Names, c.LostHandled); len(ids) > 0 {
				c.NextRenew = now
				c.LostHandled = append(c.LostHandled, ids...)
				if n := len(c.LostHandled); n > 8 {
					c.LostHandled = slices.Clone(c.LostHandled[n-8:])
				}
				_ = s.opt.Store.PutACMECert(c)
			}
		}
		left := c.NotAfter.Sub(now)
		for _, d := range []int{3, 7, 14} {
			if left < time.Duration(d)*24*time.Hour && (c.Warned == 0 || c.Warned > d) {
				c.Warned = d
				_ = s.opt.Store.PutACMECert(c)
				s.notify(&store.Notification{User: c.OwnerID, Kind: NotifyCertificate, Severity: "warning", Action: true,
					Text: notice("cert-expiring", map[string]string{"name": c.Name, "days": strconv.Itoa(d)}), Link: "/certificates/" + c.Name})
				break
			}
		}
		if !c.AutoRenew || now.Before(c.NextRenew) {
			continue
		}
		if s.automationRow() != nil {
			// renew as the web automation account (retries follow nextTry)
			if now.Before(c.NextTry) {
				continue
			}
			if _, err := s.startOrder(c, "renew-"+newOpID(), nil); err != nil && !errors.Is(err, errOrderRunning) {
				s.log.Error("acme renew", "cert", c.Name, "err", err)
			}
			continue
		}
		if c.RenewBlocked.Before(c.NextRenew) {
			// No automation account: no order runs, so nothing counts as a
			// failure; the owner is told once per renewal period and issues
			// by hand.
			c.RenewBlocked = now
			_ = s.opt.Store.PutACMECert(c)
			s.notify(&store.Notification{User: c.OwnerID, Kind: NotifyCertificate, Severity: "warning", Action: true,
				Text: notice("cert-manual-renew", map[string]string{"name": c.Name}, "cert-manual-renew.body"), Link: "/certificates/" + c.Name})
		}
	}
}

// lostCertNames returns the ids of the lost certificate keys, marked by a force
// removal, for a certificate with these domain names that were not issued again
// yet. It asks only when an automatic
// renewal could act on the answer (an automation account and a certificate
// that renews by itself and is not due yet); any failure answers no.
func (s *Server) lostCertNames(certs []*store.ACMECert) func(names, handled []string) []string {
	none := func([]string, []string) []string { return nil }
	now, wanted := s.now(), false
	for _, c := range certs {
		wanted = wanted || c.AutoRenew && !c.NotAfter.IsZero() && now.Before(c.NextRenew)
	}
	if !wanted || s.automationRow() == nil {
		return none
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := s.automationLoginOnce(ctx)
	if err != nil {
		return none
	}
	defer ws.conn.Close()
	page, err := ws.conn.NodeSummary(ctx, "", "", "")
	if err != nil {
		return none
	}
	type mark struct{ id, names string }
	var marks []mark
	for _, l := range page.Lost {
		if l.Kind == control.HolderCertKey && l.ID != "" && len(l.Names) > 0 {
			marks = append(marks, mark{l.ID, strings.Join(slices.Sorted(slices.Values(l.Names)), "\x00")})
		}
	}
	// The ids of the marks for these names that were not issued again yet.
	return func(names, handled []string) []string {
		key := strings.Join(slices.Sorted(slices.Values(names)), "\x00")
		var out []string
		for _, m := range marks {
			if m.names == key && !slices.Contains(handled, m.id) {
				out = append(out, m.id)
			}
		}
		return out
	}
}

// ---- handlers (system administrators) ----

func (s *Server) handleACMECAs(w http.ResponseWriter, r *http.Request, ws *webSession) {
	out := []acme.CAInfo{}
	for _, c := range s.opt.ACME.List() {
		out = append(out, c.Info())
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// acmeUses marks the web's use of ACME provider account (and keeps the
// other marks right) before a definition or the automatic issuance names
// it; an account that is not an ACME provider account is 422.
func (s *Server) acmeUses(w http.ResponseWriter, r *http.Request, ws *webSession, account string) bool {
	if account == "" {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "account: an ACME provider account")
		return false
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error { return s.syncACMEUses(ctx, c, ws, account) })
	var he *httpErr
	if errors.As(err, &he) && he.code == "provider-missing" {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "account: no ACME provider account "+account+" (설정 › 외부 공급자)")
		return false
	}
	if err != nil {
		s.writeBackendError(w, ws, err)
		return false
	}
	return true
}

// acmeUsesAfter drops the marks of ACME accounts nothing names any more
// (after a definition is removed or the automatic issuance changed).
func (s *Server) acmeUsesAfter(r *http.Request, ws *webSession) {
	ctx, cancel := s.callCtx(r)
	defer cancel()
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error { return s.syncACMEUses(ctx, c, ws, "") }); err != nil {
		s.log.Warn("acme: provider account marks", "err", err)
	}
}

type certView struct {
	*store.ACMECert
	Running bool `json:"running"`
}

func (s *Server) certView(c *store.ACMECert) certView {
	s.acme.mu.Lock()
	defer s.acme.mu.Unlock()
	return certView{c, s.acme.running[c.Name]}
}

func (s *Server) handleACMECerts(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	cs, err := s.opt.Store.ListACMECerts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := []certView{}
	for _, c := range cs {
		out = append(out, s.certView(c))
	}
	// The store is reached through the caller's own sfcd session.
	issued, err := s.acmeIssued(cs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "certStore": true, "issued": issued})
}

func checkCertNames(names []string) error {
	if len(names) == 0 || len(names) > 100 {
		return errors.New("1..100 names")
	}
	seen := map[string]bool{}
	for _, n := range names {
		base := strings.TrimPrefix(n, "*.")
		if seen[n] || base == "" || strings.Contains(base, "*") || strings.Count(base, ".") < 1 {
			return fmt.Errorf("invalid or repeated name %q", n)
		}
		if err := dns.CheckPattern(strings.ReplaceAll(base, ".", "-")); err != nil {
			return fmt.Errorf("invalid name %q", n)
		}
		seen[n] = true
	}
	return nil
}

func checkKeyTypes(kts []string) error {
	if len(kts) == 0 || len(kts) > 5 {
		return errors.New("1..5 key types")
	}
	for _, k := range kts {
		if _, err := acme.NewKeyTypeCheck(acme.KeyType(k)); err != nil {
			return err
		}
	}
	return nil
}

// POST /acme/certs {name, names, account, keyTypes?, autoRenew?}
func (s *Server) handleACMEAddCert(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Name      string            `json:"name"`
		Names     []string          `json:"names"`
		Account   string            `json:"account"`
		KeyTypes  []string          `json:"keyTypes"`
		AutoRenew *bool             `json:"autoRenew"`
		Methods   map[string]string `json:"methods"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	if !certNameRE.MatchString(req.Name) {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "name: lowercase letters, digits and '-', at most 63")
		return
	}
	for i := range req.Names {
		req.Names[i] = strings.ToLower(strings.TrimSuffix(req.Names[i], "."))
	}
	if err := checkCertNames(req.Names); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	if len(req.KeyTypes) == 0 {
		for _, k := range acme.DefaultKeyTypes {
			req.KeyTypes = append(req.KeyTypes, string(k))
		}
	}
	if err := checkKeyTypes(req.KeyTypes); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	if !s.acmeUses(w, r, ws, req.Account) {
		return
	}
	methods, ok := s.checkCertMethods(w, req.Names, req.Methods)
	if !ok {
		return
	}
	auto := true
	if req.AutoRenew != nil {
		auto = *req.AutoRenew
	}
	c := &store.ACMECert{Name: req.Name, Names: req.Names, Account: req.Account, KeyTypes: req.KeyTypes, Methods: methods, AutoRenew: auto, OwnerID: ws.user.ID, CreatedBy: ws.user.Username, CreatedAt: s.now()}
	if err := s.opt.Store.CreateACMECert(c); errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "exists", "a certificate with this name exists")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "acme", "add-certificate", c.Name, nil, c)
	writeJSON(w, http.StatusCreated, map[string]any{"certificate": s.certView(c)})
}

func (s *Server) loadCert(w http.ResponseWriter, r *http.Request) (*store.ACMECert, bool) {
	c, err := s.opt.Store.GetACMECert(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "missing", "no such certificate")
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return nil, false
	}
	return c, true
}

func (s *Server) handleACMECert(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	c, ok := s.loadCert(w, r)
	if !ok {
		return
	}
	orders, _ := s.opt.Store.ListACMEOrders(c.Name, 20)
	ctx, cancel := s.callCtx(r)
	methods, reasons := s.certMethods(ctx, ws, c.Names, c.Methods)
	cancel()
	writeJSON(w, http.StatusOK, map[string]any{"certificate": s.certView(c), "orders": orders, "methods": methods, "methodReasons": reasons})
}

// certMethods says how each name would be validated now: "dns-01",
// "http-01", or nil with a reason (no-domain: neither method is possible;
// not-registered: HTTP-01 but not under a registered cluster domain;
// no-responder: HTTP-01 but the cluster has no responder address). A
// domain list that cannot be read leaves HTTP-01 names unchecked.
func (s *Server) certMethods(ctx context.Context, ws *webSession, names []string, chosen map[string]string) (map[string]any, map[string]string) {
	methods, reasons := map[string]any{}, map[string]string{}
	var domains []string
	var responder bool
	var domErr error
	read := false
	for _, n := range names {
		m, err := s.acmeMethodFor(n, chosen[n])
		if err != nil {
			methods[n], reasons[n] = nil, "no-domain"
			continue
		}
		if m == acme.HTTP01 {
			if !read {
				domains, domErr = s.orderDomains(ctx, ws)
				if domErr == nil {
					responder, domErr = acmeResponderSet(ctx, ws)
				}
				read = true
			}
			if domErr == nil && !slices.ContainsFunc(domains, func(d string) bool { return certstore.DomainCovers(d, n) }) {
				methods[n], reasons[n] = nil, "not-registered"
				continue
			}
			if domErr == nil && !responder {
				methods[n], reasons[n] = nil, "no-responder"
				continue
			}
		}
		methods[n] = m
	}
	return methods, reasons
}

// checkCertMethods checks the chosen methods (names of the definition,
// dns-01 or http-01, and possible now) and every other name's automatic
// one. It writes the error itself; an empty choice is nil.
func (s *Server) checkCertMethods(w http.ResponseWriter, names []string, methods map[string]string) (map[string]string, bool) {
	for n, m := range methods {
		if !slices.Contains(names, n) {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "methods: "+n+" is not one of the names")
			return nil, false
		}
		if m != acme.DNS01 && m != acme.HTTP01 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "methods: "+n+" must be dns-01 or http-01")
			return nil, false
		}
		if m == acme.HTTP01 && strings.HasPrefix(n, "*.") {
			writeError(w, http.StatusUnprocessableEntity, "wildcard-needs-dns", n+": a wildcard needs DNS-01")
			return nil, false
		}
	}
	for _, n := range names {
		if _, err := s.acmeMethodFor(n, methods[n]); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "no-domain", err.Error())
			return nil, false
		}
	}
	if len(methods) == 0 {
		return nil, true
	}
	return maps.Clone(methods), true
}

// PUT /acme/certs/{name} {autoRenew, keyTypes, methods?}: methods, when
// given, replaces the chosen methods ({} goes back to automatic).
func (s *Server) handleACMEUpdateCert(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		AutoRenew bool               `json:"autoRenew"`
		KeyTypes  []string           `json:"keyTypes"`
		Methods   *map[string]string `json:"methods"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	c, ok := s.loadCert(w, r)
	if !ok {
		return
	}
	if err := checkKeyTypes(req.KeyTypes); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	methods := c.Methods
	if req.Methods != nil {
		if methods, ok = s.checkCertMethods(w, c.Names, *req.Methods); !ok {
			return
		}
	}
	before := map[string]any{"autoRenew": c.AutoRenew, "keyTypes": c.KeyTypes, "methods": c.Methods}
	c.AutoRenew, c.KeyTypes, c.Methods = req.AutoRenew, req.KeyTypes, methods
	if !c.AutoRenew {
		// The retry state belongs to automatic renewal.
		c.NextTry, c.Failures = time.Time{}, 0
	}
	if err := s.opt.Store.PutACMECert(c); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "acme", "update-certificate", c.Name, before, map[string]any{"autoRenew": c.AutoRenew, "keyTypes": c.KeyTypes, "methods": c.Methods})
	writeJSON(w, http.StatusOK, map[string]any{"certificate": s.certView(c)})
}

// DELETE /acme/certs/{name}: forget the definition (the certificate store
// entry is not touched; revoke first if the key may have leaked).
func (s *Server) handleACMEDeleteCert(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	name := r.PathValue("name")
	if err := s.opt.Store.DeleteACMECert(name); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "missing", "no such certificate")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "acme", "delete-certificate", name, nil, nil)
	s.acmeUsesAfter(r, ws)
	w.WriteHeader(http.StatusNoContent)
}

// POST /acme/certs/{name}/issue {opId} → 202 {order}. The order runs in the
// background; poll GET /acme/certs/{name}. The same opId returns that order.
func (s *Server) handleACMEIssue(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID string `json:"opId"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !uuidRE.MatchString(req.OpID) {
		writeError(w, http.StatusBadRequest, "bad-request", "opId must be a UUID")
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	c, ok := s.loadCert(w, r)
	if !ok {
		return
	}
	if o, err := s.opt.Store.GetACMEOrder(c.Name, req.OpID); err == nil {
		writeJSON(w, http.StatusAccepted, map[string]any{"order": o})
		return
	}
	o, err := s.startOrder(c, req.OpID, ws)
	if errors.Is(err, errOrderRunning) {
		writeError(w, http.StatusConflict, "running", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "acme", "issue", c.Name, nil, map[string]any{"order": o.ID})
	writeJSON(w, http.StatusAccepted, map[string]any{"order": o})
}

// GET /acme/certs/{name}/chain: the public chain (PEM).
func (s *Server) handleACMEChain(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	c, ok := s.loadCert(w, r)
	if !ok {
		return
	}
	if c.ChainPEM == "" {
		writeError(w, http.StatusNotFound, "missing", "not issued yet")
		return
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	w.Header().Set("Content-Disposition", `attachment; filename="`+c.Name+`.pem"`)
	_, _ = w.Write([]byte(c.ChainPEM))
}

// POST /acme/certs/{name}/revoke {confirm:"<name>"}: cannot be undone.
func (s *Server) handleACMERevoke(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Confirm string            `json:"confirm"`
		Reason  acme.RevokeReason `json:"reason"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	if req.Reason == "" {
		req.Reason = "unspecified"
	}
	if _, ok := acme.RevokeReasons[req.Reason]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "reason: keyCompromise, superseded, cessationOfOperation or unspecified")
		return
	}
	c, ok := s.loadCert(w, r)
	if !ok {
		return
	}
	if req.Confirm != c.Name {
		writeError(w, http.StatusBadRequest, "confirm-mismatch", "type the certificate name to confirm")
		return
	}
	chain := pemChain(c.ChainPEM)
	if len(chain) == 0 {
		writeError(w, http.StatusConflict, "not-issued", "nothing to revoke")
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	acct, ca, key, err := s.acmeOpen(ctx, c.Account, ws)
	if err != nil {
		writeError(w, http.StatusConflict, "account", err.Error())
		return
	}
	err = ca.Revoke(ctx, key, acct.URL, chain[0], req.Reason)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ca-revoke", err.Error())
		return
	}
	before := c.Fingerprint
	c.AutoRenew = false
	_ = s.opt.Store.PutACMECert(c)
	s.audit(ws, "", "acme", "revoke", c.Name, map[string]any{"fingerprint": before}, map[string]any{"revoked": true, "reason": req.Reason})
	writeJSON(w, http.StatusOK, map[string]any{"certificate": s.certView(c), "revoked": before})
}

// acmeAuthoritative asks every authoritative name server of t's domain for
// the TXT values (not recursive, so no cache answers). It returns what is
// still missing ("" when all servers answer every value) and the servers
// asked.
func (s *Server) acmeAuthoritative(ctx context.Context, t *txtSet) (string, []string) {
	res := s.opt.Resolver
	if res == nil {
		res = dns.NetResolver{}
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var servers []string
	var nsErr error
	for _, pub := range dns.PublicResolvers {
		ans, err := res.Query(qctx, pub, t.domain.Domain, "NS", true)
		if err == nil && len(ans.Values) > 0 {
			servers = ans.Values
			break
		}
		nsErr = err
	}
	if len(servers) == 0 {
		return fmt.Sprintf("%s: no name servers found for %s (%v)", t.fqdn, t.domain.Domain, nsErr), nil
	}
	slices.Sort(servers)
	for _, ns := range servers {
		ans, err := res.Query(qctx, strings.TrimSuffix(ns, ".")+":53", t.fqdn, "TXT", false)
		if err != nil {
			return fmt.Sprintf("%s at %s: %v", t.fqdn, ns, err), servers
		}
		for _, v := range t.values {
			if !slices.Contains(ans.Values, v) {
				return fmt.Sprintf("%s at %s", t.fqdn, ns), servers
			}
		}
	}
	return "", servers
}
