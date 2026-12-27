// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// External DNS (UI-54~56, devel/design/web-dns-plan.md). The web app calls
// the DNS provider itself; sfcd is asked who the user is and which tenants
// they manage, and lends the provider account's token
// (devel/design/provider-accounts.md, provider_keys.go).

// writeDNSError maps a provider error.
func writeDNSError(w http.ResponseWriter, err error) {
	var e *dns.Error
	if !errors.As(err, &e) {
		writeError(w, http.StatusBadGateway, "dns-unavailable", err.Error())
		return
	}
	status := map[dns.Kind]int{
		dns.AuthFailed: http.StatusBadGateway, dns.Forbidden: http.StatusBadGateway, dns.NotFound: http.StatusNotFound,
		dns.RateLimited: http.StatusTooManyRequests, dns.Invalid: http.StatusUnprocessableEntity, dns.Conflict: http.StatusConflict,
		dns.Unavailable: http.StatusBadGateway,
	}[e.Kind]
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", itoa(int(e.RetryAfter/time.Second)))
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": "dns-" + string(e.Kind), "message": "DNS provider: " + string(e.Kind), "detail": e.Detail}})
}

func itoa(n int) string { return strconv.Itoa(n) }

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// dnsAccess is what the caller may do in DNS.
type dnsAccess struct {
	admin   bool
	manages map[string]bool // tenants the user manages
	member  map[string]bool // tenants the user belongs to
}

func (s *Server) dnsAccess(w http.ResponseWriter, r *http.Request, ws *webSession) (*dnsAccess, bool) {
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var who sfc.Whoami
	var tenants []sfc.TenantView
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		if who, err = c.Whoami(ctx); err != nil {
			return err
		}
		tenants, err = c.Tenants(ctx)
		return err
	})
	if err != nil {
		s.writeBackendError(w, ws, err)
		return nil, false
	}
	return newDNSAccess(who.User.SystemAdmin, tenants), true
}

func newDNSAccess(admin bool, tenants []sfc.TenantView) *dnsAccess {
	a := &dnsAccess{admin: admin, manages: map[string]bool{}, member: map[string]bool{}}
	for _, t := range tenants {
		a.member[t.ID] = true
		if t.Role == sfc.RoleManager {
			a.manages[t.ID] = true
		}
	}
	return a
}

// ranges returns the name patterns the caller may write in d (nil for an
// administrator, meaning everything) and the tenant they belong to.
func (a *dnsAccess) ranges(d *store.DNSDomain, manage bool) (patterns []string, tenants []string) {
	for _, as := range d.Assignments {
		if (manage && a.manages[as.Tenant]) || (!manage && a.member[as.Tenant]) {
			patterns = append(patterns, as.Names...)
			tenants = append(tenants, as.Tenant)
		}
	}
	return
}

// loanTenant is the tenant a non-administrator borrows d's token through
// (§4.1): one whose assignment in d they belong to (manage: manage). An
// administrator borrows as one ("").
func (a *dnsAccess) loanTenant(d *store.DNSDomain, manage bool) string {
	if a.admin {
		return ""
	}
	_, tenants := a.ranges(d, manage)
	if len(tenants) > 0 {
		return tenants[0]
	}
	// handleDNSPlan and handleDNSApply let any tenant manager in; the
	// change itself is checked against their ranges here
	set := a.member
	if manage {
		set = a.manages
	}
	if ts := slices.Sorted(maps.Keys(set)); len(ts) > 0 {
		return ts[0]
	}
	return ""
}

// recordsLoanTenant is loanTenant for the cluster-record routes, which read
// the provider zone for whoever may see the domain's records.
func (s *Server) recordsLoanTenant(ctx context.Context, ws *webSession, c sfc.Conn, domain string) string {
	if ws.user.SystemAdmin {
		return ""
	}
	d, err := s.opt.Store.GetDNSDomain(domain)
	if err != nil {
		return ""
	}
	tenants, err := c.Tenants(ctx)
	if err != nil {
		return ""
	}
	return newDNSAccess(false, tenants).loanTenant(d, false)
}

// tenantFor returns the tenant whose assignment covers name for this
// caller ("" if none).
func (a *dnsAccess) tenantFor(d *store.DNSDomain, name string) string {
	for _, as := range d.Assignments {
		if a.manages[as.Tenant] && dns.InRange(name, as.Names) {
			return as.Tenant
		}
	}
	return ""
}

// dnsProvider opens the provider of p with a token lent to ws (through
// tenant for a non-administrator, loanTenant). purpose is dns-read or
// dns-change. It writes the error itself.
func (s *Server) dnsProvider(w http.ResponseWriter, r *http.Request, ws *webSession, tenant string, p *store.DNSProvider, purpose string) (dns.Provider, bool) {
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	prov, err := s.openDNS(ctx, ws, tenant, p, purpose)
	if err != nil {
		writeDNSOpenError(w, err)
		return nil, false
	}
	return prov, true
}

// openDNS borrows the token of account p.ID and opens its provider. The
// token goes only to the adapter. A row that has no vendor yet takes the
// account's. who is the person asking (tenant: the tenant a
// non-administrator asks through); nil is unattended work.
func (s *Server) openDNS(ctx context.Context, who *webSession, tenant string, p *store.DNSProvider, purpose string) (dns.Provider, error) {
	acct, key, err := s.providerKey(ctx, who, tenant, p.ID, control.ProviderDNS, purpose)
	if err != nil {
		return nil, err
	}
	defer key.Clear()
	if p.Vendor != acct.Vendor {
		p.Vendor = acct.Vendor
		_ = s.opt.Store.PutDNSProvider(p)
	}
	return s.opt.DNS.Open(acct.Vendor, p.ID, string(key.AccessKey))
}

// writeDNSOpenError maps an openDNS error: a borrow error or a provider one.
func writeDNSOpenError(w http.ResponseWriter, err error) {
	var de *dns.Error
	if errors.As(err, &de) {
		writeDNSError(w, err)
		return
	}
	he := providerKeyHTTPError(err)
	writeError(w, he.status, he.code, he.msg)
}

// dnsRow is the observation row of account id (a new one when the web has
// not used the account yet).
func (s *Server) dnsRow(id string) (*store.DNSProvider, error) {
	p, err := s.opt.Store.GetDNSProvider(id)
	if errors.Is(err, store.ErrNotFound) {
		return &store.DNSProvider{ID: id}, nil
	}
	return p, err
}

func (s *Server) loadDomain(w http.ResponseWriter, r *http.Request) (*store.DNSDomain, *store.DNSProvider, bool) {
	d, err := s.opt.Store.GetDNSDomain(r.PathValue("domain"))
	if errors.Is(err, store.ErrNotFound) {
		// a registered domain without a provider, or no such domain
		writeError(w, http.StatusConflict, "no-provider", "no DNS provider is attached to this domain")
		return nil, nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return nil, nil, false
	}
	p, err := s.dnsRow(d.Provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "provider of "+d.Domain+": "+err.Error())
		return nil, nil, false
	}
	return d, p, true
}

func (s *Server) dnsCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 30*time.Second)
}

// ---- vendors and provider connections (system administrators) ----

func (s *Server) handleDNSVendors(w http.ResponseWriter, r *http.Request, ws *webSession) {
	type vendorView struct {
		dns.ProviderInfo
		Capabilities dns.Capabilities `json:"capabilities"`
	}
	out := []vendorView{}
	for _, v := range s.opt.DNS.Vendors() {
		info := v.Info
		info.Ready = v.New != nil
		out = append(out, vendorView{info, v.Capabilities})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// dnsProviderView is one row of GET /dns/providers: a provider account
// with the dns feature and what the web observed of it.
type dnsProviderView struct {
	*store.DNSProvider
	KeyHint string `json:"keyHint,omitempty"`
	Uses    camel  `json:"uses"` // []control.ProviderUse of the dns feature
}

// GET /dns/providers → {revision, items}: the provider accounts with the
// dns feature (설정 › 외부 공급자 connects them), joined with the web's
// observations. id is the account name.
func (s *Server) handleDNSProviders(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	ctx, cancel := s.callCtx(r)
	defer cancel()
	var page control.ProviderAccountsPage
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		reply, err := c.QueryProviderAccounts(ctx, control.ProviderDNS)
		page = reply.Page
		return err
	}); err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	out := []dnsProviderView{}
	for _, a := range page.Accounts {
		p, err := s.dnsRow(a.Name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		p.Vendor = a.Vendor
		if p.TokenExpires.IsZero() && a.TokenExpires > 0 {
			p.TokenExpires = time.Unix(a.TokenExpires, 0)
		}
		uses := []control.ProviderUse{}
		for _, u := range a.Uses {
			if u.Feature == control.ProviderDNS {
				uses = append(uses, u)
			}
		}
		out = append(out, dnsProviderView{DNSProvider: p, KeyHint: a.KeyHint, Uses: camel{uses}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": page.Revision, "items": out})
}

// checkProvider runs Check and records the result on p.
func (s *Server) checkProvider(ctx context.Context, prov dns.Provider, p *store.DNSProvider) (dns.Account, error) {
	acct, err := prov.Check(ctx)
	p.LastCheck = s.now()
	p.LastCheckOK = err == nil
	p.LastError = ""
	if err != nil {
		p.LastError = string(dns.KindOf(err))
		return acct, err
	}
	p.Account, p.TokenExpires, p.Remaining, p.ResetAt = acct.Name, acct.ExpiresAt, acct.Remaining, acct.ResetAt
	return acct, nil
}

// checkDNSToken checks a token a provider account is being connected with
// (or given) before it is sealed (devel/design/provider-accounts.md §3) and
// keeps the observation. It answers the provider's token expiry.
func (s *Server) checkDNSToken(ctx context.Context, account, vendor, token string) (time.Time, error) {
	prov, err := s.opt.DNS.Open(vendor, account, token)
	if err != nil {
		return time.Time{}, dnsHTTPError(err)
	}
	p, err := s.dnsRow(account)
	if err != nil {
		return time.Time{}, err
	}
	p.Vendor = vendor
	acct, err := s.checkProvider(ctx, prov, p)
	if err != nil {
		return time.Time{}, dnsHTTPError(err)
	}
	if err := s.opt.Store.PutDNSProvider(p); err != nil {
		return time.Time{}, err
	}
	return acct.ExpiresAt, nil
}

// dnsHTTPError is writeDNSError's answer as an error (for sharedCreate).
func dnsHTTPError(err error) error {
	var e *dns.Error
	if !errors.As(err, &e) {
		return &httpErr{http.StatusBadGateway, "dns-unavailable", err.Error()}
	}
	status := map[dns.Kind]int{dns.NotFound: http.StatusNotFound, dns.RateLimited: http.StatusTooManyRequests, dns.Invalid: http.StatusUnprocessableEntity, dns.Conflict: http.StatusConflict}[e.Kind]
	if status == 0 {
		status = http.StatusBadGateway
	}
	return &httpErr{status, "dns-" + string(e.Kind), "DNS provider: " + string(e.Kind)}
}

func (s *Server) loadProvider(w http.ResponseWriter, r *http.Request) (*store.DNSProvider, bool) {
	p, err := s.dnsRow(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return nil, false
	}
	return p, true
}

// POST /dns/providers/{id}/check: borrow the token and check it now.
func (s *Server) handleDNSCheckProvider(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	p, ok := s.loadProvider(w, r)
	if !ok {
		return
	}
	prov, ok := s.dnsProvider(w, r, ws, "", p, "dns-read")
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	acct, err := s.checkProvider(ctx, prov, p)
	cancel()
	_ = s.opt.Store.PutDNSProvider(p)
	if err != nil {
		writeDNSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": p, "account": acct})
}

// GET /dns/providers/{id}/domains: domains of the account, for import.
func (s *Server) handleDNSProviderDomains(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	p, ok := s.loadProvider(w, r)
	if !ok {
		return
	}
	prov, ok := s.dnsProvider(w, r, ws, "", p, "dns-read")
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	ds, err := prov.ListDomains(ctx)
	cancel()
	if err != nil {
		writeDNSError(w, err)
		return
	}
	type row struct {
		dns.Domain
		Connected  bool  `json:"connected"`            // this connection is attached
		Registered *bool `json:"registered,omitempty"` // in the cluster domain list (absent: not readable)
	}
	ctx, cancel = s.callCtx(r)
	reg := registeredDomains(ctx, ws)
	cancel()
	out := []row{}
	for _, d := range ds {
		c, err := s.opt.Store.GetDNSDomain(d.Name)
		v := row{Domain: d, Connected: err == nil && c.Provider == p.ID}
		if reg != nil {
			b := reg[d.Name]
			v.Registered = &b
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// ---- domains ----

func checkAssignments(as []store.DNSAssignment) error {
	seen := map[string]bool{}
	for _, a := range as {
		if a.Tenant == "" || seen[a.Tenant] {
			return errors.New("each assignment needs a distinct tenant")
		}
		seen[a.Tenant] = true
		if len(a.Names) == 0 || len(a.Names) > 50 {
			return errors.New("an assignment has 1..50 names")
		}
		for _, n := range a.Names {
			if err := dns.CheckPattern(n); err != nil {
				return err
			}
		}
	}
	return nil
}

// PUT /dns/domains/{domain} {defaultTtl, assignments}
func (s *Server) handleDNSUpdateDomain(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		DefaultTTL  int                   `json:"defaultTtl"`
		Assignments []store.DNSAssignment `json:"assignments"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	d, _, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	if err := checkAssignments(req.Assignments); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	}
	if req.DefaultTTL < 1 || req.DefaultTTL > 86400*7 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "defaultTtl must be 1..604800")
		return
	}
	before := *d
	d.DefaultTTL = req.DefaultTTL
	d.Assignments = req.Assignments
	if d.Assignments == nil {
		d.Assignments = []store.DNSAssignment{}
	}
	if err := s.opt.Store.PutDNSDomain(d); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "dns", "update-domain", d.Domain, before, d)
	writeJSON(w, http.StatusOK, map[string]any{"domain": d})
}

// ---- records ----

type recordView struct {
	dns.RRSet
	Fingerprint string            `json:"fingerprint"`
	Managed     *store.DNSManaged `json:"managed,omitempty"`
	Outside     bool              `json:"outside"`  // not a name Seafield Cluster manages (admin view)
	Writable    bool              `json:"writable"` // the caller may change it
}

// GET /dns/domains/{domain}/records — read from the provider every time.
// A tenant manager sees only names in their assigned range.
func (s *Server) handleDNSRecords(w http.ResponseWriter, r *http.Request, ws *webSession) {
	a, ok := s.dnsAccess(w, r, ws)
	if !ok {
		return
	}
	d, p, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	var mine []string
	if !a.admin {
		var tenants []string
		mine, tenants = a.ranges(d, false)
		if len(tenants) == 0 {
			writeError(w, http.StatusForbidden, "denied", "no access to this domain")
			return
		}
	}
	writable, _ := a.ranges(d, true)
	prov, ok := s.dnsProvider(w, r, ws, a.loanTenant(d, false), p, "dns-read")
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	z, err := prov.GetZone(ctx, d.Domain)
	cancel()
	if err != nil {
		writeDNSError(w, err)
		return
	}
	managed, _ := s.opt.Store.ListDNSManaged(d.Domain)
	var all []string
	for _, as := range d.Assignments {
		all = append(all, as.Names...)
	}
	out := []recordView{}
	for _, set := range z.Sets {
		if !a.admin && !dns.InRange(set.Name, mine) {
			continue
		}
		v := recordView{RRSet: set, Fingerprint: dns.Fingerprint(&set), Managed: managed[set.Key().String()]}
		v.Outside = v.Managed == nil && !dns.InRange(set.Name, all)
		v.Writable = a.admin || dns.InRange(set.Name, writable)
		out = append(out, v)
	}
	// managed marks whose record is gone (orphans)
	var orphans []*store.DNSManaged
	for k, m := range managed {
		name, typ, _ := strings.Cut(k, "|")
		if z.Find(dns.Key{Name: name, Type: typ}) == nil && (a.admin || dns.InRange(name, mine)) {
			orphans = append(orphans, m)
		}
	}
	sort.Slice(orphans, func(i, j int) bool { return orphans[i].Name+orphans[i].Type < orphans[j].Name+orphans[j].Type })
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "orphans": orphans, "capabilities": prov.Capabilities(), "readAt": rfc3339(s.now())})
}

type dnsChangeReq struct {
	Upsert []dns.RRSet `json:"upsert"`
	Delete []dns.Key   `json:"delete"`
	// Outside must be true to change a record Seafield Cluster did not make and no
	// tenant is assigned (administrators only; the confirm dialog).
	Outside bool `json:"outside"`
	// Adopt (with Outside) lists outside A or AAAA sets this change writes
	// that become Seafield Cluster records: they get a managed mark and
	// follow the domain's linked servers from then on ("클러스터로 돌리기").
	// Administrators only; each must be an A or AAAA upsert here.
	Adopt  []dns.Key `json:"adopt,omitempty"`
	Tenant string    `json:"tenant"` // optional: the tenant the change is for
	App    string    `json:"app"`    // optional: the app whose ingress needs it
}

type plannedChange struct {
	Name        string     `json:"name"`
	Type        string     `json:"type"`
	Before      *dns.RRSet `json:"before"`
	After       *dns.RRSet `json:"after"`
	Fingerprint string     `json:"fingerprint"` // of Before; apply must see the same
	Tenant      string     `json:"tenant,omitempty"`
	Outside     bool       `json:"outside,omitempty"` // a record Seafield Cluster does not manage (stays unmarked)
}

// planDNS checks a change request against the caller's range and the zone
// and returns the planned changes. It writes the error itself.
func (s *Server) planDNS(w http.ResponseWriter, a *dnsAccess, d *store.DNSDomain, prov dns.Provider, z dns.Zone, req *dnsChangeReq) ([]plannedChange, bool) {
	if len(req.Upsert)+len(req.Delete) == 0 || len(req.Upsert)+len(req.Delete) > 200 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "1..200 changes")
		return nil, false
	}
	adopt := map[dns.Key]bool{}
	if len(req.Adopt) > 0 && (!a.admin || !req.Outside) {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "adopt is for administrators, with outside")
		return nil, false
	}
	for _, k := range req.Adopt {
		upserted := slices.ContainsFunc(req.Upsert, func(u dns.RRSet) bool { return u.Key() == k })
		if (k.Type != "A" && k.Type != "AAAA") || !upserted {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "adopt takes only A and AAAA record sets this change writes: "+k.Name+" "+k.Type)
			return nil, false
		}
		adopt[k] = true
	}
	caps := prov.Capabilities()
	managed, _ := s.opt.Store.ListDNSManaged(d.Domain)
	var assigned []string
	for _, as := range d.Assignments {
		assigned = append(assigned, as.Names...)
	}
	seen := map[dns.Key]bool{}
	var out []plannedChange
	add := func(k dns.Key, after *dns.RRSet) bool {
		if seen[k] {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "a record set appears twice: "+k.Name+" "+k.Type)
			return false
		}
		seen[k] = true
		tenant := ""
		outside := false
		if !a.admin {
			if tenant = a.tenantFor(d, k.Name); tenant == "" {
				writeError(w, http.StatusForbidden, "out-of-range", k.Name+" is outside the names assigned to your tenants")
				return false
			}
		} else if managed[k.String()] == nil && !dns.InRange(k.Name, assigned) {
			if !req.Outside {
				writeError(w, http.StatusConflict, "outside", k.Name+" "+k.Type+" is not managed by Seafield Cluster; confirm to change it")
				return false
			}
			// an adopted A/AAAA upsert becomes Seafield's own; anything else
			// (e.g. deleting the CNAME that stood at the name) stays outside
			outside = !(adopt[k] && after != nil)
		}
		before := z.Find(k)
		var bp *dns.RRSet
		if before != nil {
			cp := *before
			bp = &cp
		}
		out = append(out, plannedChange{Name: k.Name, Type: k.Type, Before: bp, After: after, Fingerprint: dns.Fingerprint(before), Tenant: tenant, Outside: outside})
		return true
	}
	for i := range req.Upsert {
		u := req.Upsert[i]
		if u.TTL == 0 {
			u.TTL = d.DefaultTTL
		}
		if err := dns.CheckSet(u, caps); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
			return nil, false
		}
		if !add(u.Key(), &u) {
			return nil, false
		}
	}
	for _, k := range req.Delete {
		if z.Find(k) == nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "no record set "+k.Name+" "+k.Type+" to delete")
			return nil, false
		}
		if !add(k, nil) {
			return nil, false
		}
	}
	return out, true
}

func changeSet(cs []plannedChange) dns.ChangeSet {
	var c dns.ChangeSet
	for _, p := range cs {
		if p.After != nil {
			c.Upsert = append(c.Upsert, *p.After)
		} else {
			c.Delete = append(c.Delete, dns.Key{Name: p.Name, Type: p.Type})
		}
	}
	return c
}

// POST /dns/domains/{domain}/plan {upsert, delete, outside?} → planned
// changes with the fingerprint of each set as read now, and the provider's
// validation problems. Nothing changes.
func (s *Server) handleDNSPlan(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req dnsChangeReq
	if !readJSON(w, r, &req) {
		return
	}
	a, ok := s.dnsAccess(w, r, ws)
	if !ok {
		return
	}
	d, p, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	if !a.admin && len(a.manages) == 0 {
		writeError(w, http.StatusForbidden, "denied", "no access to this domain")
		return
	}
	prov, ok := s.dnsProvider(w, r, ws, a.loanTenant(d, true), p, "dns-read")
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	z, err := prov.GetZone(ctx, d.Domain)
	if err != nil {
		writeDNSError(w, err)
		return
	}
	plan, ok := s.planDNS(w, a, d, prov, z, &req)
	if !ok {
		return
	}
	problems := []dns.Problem{}
	if v, ok := prov.(dns.Validator); ok && prov.Capabilities().Validate {
		ps, err := v.Validate(ctx, d.Domain, changeSet(plan))
		if err != nil {
			writeDNSError(w, err)
			return
		}
		if ps != nil {
			problems = ps
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": plan, "problems": problems})
}

// POST /dns/domains/{domain}/apply {opId, upsert, delete, outside?, basis}
// basis maps "name|type" to the fingerprint the plan showed. The zone is
// read again; if any set differs, nothing is applied (409 zone-changed).
// The same opId returns the stored result instead of applying again.
func (s *Server) handleDNSApply(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		dnsChangeReq
		OpID  string            `json:"opId"`
		Basis map[string]string `json:"basis"`
		// RevertOf names the history row this change puts back (from
		// /history/{id}/revert). It is a label on the new row only.
		RevertOf string `json:"revertOf,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !uuidRE.MatchString(req.OpID) {
		writeError(w, http.StatusBadRequest, "bad-request", "opId must be a UUID")
		return
	}
	a, ok := s.dnsAccess(w, r, ws)
	if !ok {
		return
	}
	d, p, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	raw, _ := json.Marshal(req.dnsChangeReq)
	dg := sha256hex(append(append(raw, mustJSON(req.Basis)...), req.RevertOf...))
	if h, err := s.opt.Store.GetDNSHistory(d.Domain, req.OpID); err == nil {
		if h.Digest != dg || h.User != ws.user.ID {
			writeError(w, http.StatusConflict, "op-conflict", "this opId was already used for a different change")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"history": h})
		return
	}
	if !a.admin && len(a.manages) == 0 {
		writeError(w, http.StatusForbidden, "denied", "no access to this domain")
		return
	}
	if req.RevertOf != "" {
		if _, err := s.opt.Store.GetDNSHistory(d.Domain, req.RevertOf); err != nil || req.RevertOf == req.OpID {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "revertOf: no such change in this domain")
			return
		}
	}
	prov, ok := s.dnsProvider(w, r, ws, a.loanTenant(d, true), p, "dns-change")
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	z, err := prov.GetZone(ctx, d.Domain)
	if err != nil {
		writeDNSError(w, err)
		return
	}
	plan, ok := s.planDNS(w, a, d, prov, z, &req.dnsChangeReq)
	if !ok {
		return
	}
	var changed []plannedChange
	for _, c := range plan {
		k := c.Name + "|" + c.Type
		if fp, ok := req.Basis[k]; !ok || fp != c.Fingerprint {
			changed = append(changed, c)
		}
	}
	if len(changed) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"code": "zone-changed", "message": "records changed since the plan; plan again"}, "changes": changed})
		return
	}
	if v, ok := prov.(dns.Validator); ok && prov.Capabilities().Validate {
		if ps, err := v.Validate(ctx, d.Domain, changeSet(plan)); err != nil {
			writeDNSError(w, err)
			return
		} else if len(ps) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{"code": "dns-invalid", "message": "the provider rejected the change"}, "problems": ps})
			return
		}
	}

	// The tenant a change belongs to comes from the plan: for a
	// tenant manager it is the assignment that covers the name, never a
	// value the caller sends. An administrator may name one of the domain's
	// assigned tenants.
	tenant := ""
	if a.admin {
		if req.Tenant != "" && !slices.ContainsFunc(d.Assignments, func(as store.DNSAssignment) bool { return as.Tenant == req.Tenant }) {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "tenant "+req.Tenant+" has no assignment in this domain")
			return
		}
		tenant = req.Tenant
	} else {
		for _, c := range plan {
			if tenant == "" {
				tenant = c.Tenant
			} else if c.Tenant != tenant {
				writeError(w, http.StatusUnprocessableEntity, "invalid", "one change list must stay within one tenant's names")
				return
			}
		}
		if req.Tenant != "" && req.Tenant != tenant {
			writeError(w, http.StatusForbidden, "out-of-range", "these names belong to tenant "+tenant)
			return
		}
	}
	h := &store.DNSHistory{ID: req.OpID, Domain: d.Domain, At: s.now(), User: ws.user.ID, Username: ws.user.Username, Tenant: tenant, Digest: dg, RevertOf: req.RevertOf}
	for _, c := range plan {
		h.Changes = append(h.Changes, store.DNSChange{Name: c.Name, Type: c.Type, Before: mustJSON(c.Before), After: mustJSON(c.After)})
	}
	// Record before the call, so a lost reply leaves an "unknown" row with
	// the values to compare or revert.
	h.Result = "unknown"
	if err := s.opt.Store.PutDNSHistory(h); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	res, err := prov.Apply(ctx, d.Domain, changeSet(plan))
	if err != nil {
		switch dns.KindOf(err) {
		case dns.Unavailable:
			// The provider may have applied it: read the zone to tell.
			h.Result, h.Error = "unknown", err.Error()
		default:
			h.Result, h.Error = "failed", string(dns.KindOf(err))
		}
		_ = s.opt.Store.PutDNSHistory(h)
		if h.Result == "failed" {
			s.notify(&store.Notification{User: ws.user.ID, Kind: NotifyOpFailed, Severity: "error", Tenant: h.Tenant, Text: notice("dns-failed", map[string]string{"domain": d.Domain, "error": h.Error}, bodyIf(h.Error != "", "dns-failed.error")...), Link: "/dns/" + d.Domain})
		}
		writeJSON(w, http.StatusOK, map[string]any{"history": h})
		return
	}
	h.Result, h.Snapshot = "applied", res.Snapshot
	_ = s.opt.Store.PutDNSHistory(h)
	var set []*store.DNSManaged
	var remove [][2]string
	for _, c := range plan {
		if c.After == nil {
			remove = append(remove, [2]string{c.Name, c.Type})
			continue
		}
		if c.Outside {
			continue // an outside record stays outside
		}
		set = append(set, &store.DNSManaged{Domain: d.Domain, Name: c.Name, Type: c.Type, Tenant: firstNonEmpty(c.Tenant, tenant), App: req.App, By: ws.user.Username, Fingerprint: dns.Fingerprint(c.After), At: s.now()})
	}
	_ = s.opt.Store.ApplyDNSManaged(d.Domain, set, remove)
	s.audit(ws, h.Tenant, "dns", "apply", d.Domain, nil, map[string]any{"changes": len(plan), "history": h.ID})
	writeJSON(w, http.StatusOK, map[string]any{"history": h})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// GET /dns/domains/{domain}/history?limit=
func (s *Server) handleDNSHistory(w http.ResponseWriter, r *http.Request, ws *webSession) {
	a, ok := s.dnsAccess(w, r, ws)
	if !ok {
		return
	}
	d, _, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	_, tenants := a.ranges(d, false)
	if !a.admin && len(tenants) == 0 {
		writeError(w, http.StatusForbidden, "denied", "no access to this domain")
		return
	}
	hs, err := s.opt.Store.ListDNSHistory(d.Domain, 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := []*store.DNSHistory{}
	for _, h := range hs {
		earlier, err := s.ofEarlierTenant(h)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		// An earlier tenant of the name is for system administrators.
		if a.admin || !earlier && slices.Contains(tenants, h.Tenant) {
			h.Earlier = earlier
			out = append(out, h)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// ofEarlierTenant reports whether h was made for an earlier tenant of the
// name it carries.
func (s *Server) ofEarlierTenant(h *store.DNSHistory) (bool, error) {
	if h.Tenant == "" {
		return false, nil
	}
	since, err := s.opt.Store.TenantSince(h.Tenant)
	return h.At.Unix() < since, err
}

// POST /dns/domains/{domain}/history/{id}/revert → a change request that
// puts the sets back to their before values. It is planned and applied like
// any other change (nothing is applied here).
func (s *Server) handleDNSRevert(w http.ResponseWriter, r *http.Request, ws *webSession) {
	a, ok := s.dnsAccess(w, r, ws)
	if !ok {
		return
	}
	d, _, ok := s.loadDomain(w, r)
	if !ok {
		return
	}
	h, err := s.opt.Store.GetDNSHistory(d.Domain, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "missing", "no such change")
		return
	}
	earlier, err := s.ofEarlierTenant(h)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !a.admin && (earlier || h.Tenant == "" || !a.manages[h.Tenant]) {
		writeError(w, http.StatusForbidden, "denied", "no access to this change")
		return
	}
	req := dnsChangeReq{Tenant: h.Tenant, Upsert: []dns.RRSet{}, Delete: []dns.Key{}}
	for _, c := range h.Changes {
		var before *dns.RRSet
		_ = json.Unmarshal(c.Before, &before)
		if before != nil {
			req.Upsert = append(req.Upsert, *before)
		} else {
			req.Delete = append(req.Delete, dns.Key{Name: c.Name, Type: c.Type})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"request": req, "revertOf": h.ID})
}

// DELETE /dns/domains/{domain}/history/{id} (administrators)
func (s *Server) handleDNSDeleteHistory(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !s.requireAdmin(w, r, ws) {
		return
	}
	dom, id := r.PathValue("domain"), r.PathValue("id")
	if err := s.opt.Store.DeleteDNSHistory(dom, id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "missing", "no such change")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "dns", "delete-history", dom+"/"+id, nil, nil)
	w.WriteHeader(http.StatusNoContent)
}

// GET /dns/domains/{domain}/snapshots and POST …/snapshots/{id}/restore
// (administrators, providers with Snapshots).
func (s *Server) snapshotter(w http.ResponseWriter, r *http.Request, ws *webSession) (*store.DNSDomain, dns.Snapshotter, bool) {
	if !s.requireAdmin(w, r, ws) {
		return nil, nil, false
	}
	d, p, ok := s.loadDomain(w, r)
	if !ok {
		return nil, nil, false
	}
	prov, ok := s.dnsProvider(w, r, ws, "", p, "dns-change")
	if !ok {
		return nil, nil, false
	}
	sn, ok := prov.(dns.Snapshotter)
	if !ok || !prov.Capabilities().Snapshots {
		writeError(w, http.StatusNotImplemented, "unsupported", "this provider keeps no snapshots")
		return nil, nil, false
	}
	return d, sn, true
}

func (s *Server) handleDNSSnapshots(w http.ResponseWriter, r *http.Request, ws *webSession) {
	d, sn, ok := s.snapshotter(w, r, ws)
	if !ok {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	ss, err := sn.ListSnapshots(ctx, d.Domain)
	cancel()
	if err != nil {
		writeDNSError(w, err)
		return
	}
	if ss == nil {
		ss = []dns.Snapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ss})
}

func (s *Server) handleDNSRestoreSnapshot(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Confirm string `json:"confirm"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	d, sn, ok := s.snapshotter(w, r, ws)
	if !ok {
		return
	}
	if req.Confirm != d.Domain {
		writeError(w, http.StatusBadRequest, "confirm-mismatch", "type the domain name to confirm")
		return
	}
	id := r.PathValue("id")
	ctx, cancel := s.dnsCtx(r)
	err := sn.RestoreSnapshot(ctx, d.Domain, id)
	cancel()
	if err != nil {
		writeDNSError(w, err)
		return
	}
	h := &store.DNSHistory{ID: "restore-" + randomID(9), Domain: d.Domain, At: s.now(), User: ws.user.ID, Username: ws.user.Username, Result: "applied", Snapshot: id}
	_ = s.opt.Store.PutDNSHistory(h)
	s.audit(ws, "", "dns", "restore-snapshot", d.Domain, nil, map[string]any{"snapshot": id})
	writeJSON(w, http.StatusOK, map[string]any{"history": h})
}
