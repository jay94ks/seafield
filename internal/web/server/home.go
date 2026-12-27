// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The home dashboard summary (canvas v2 HomeDashboard,
// docs/reference/web-api/59-home.md): cluster tiles, the caller's tenants
// and the 🔔 alarms in one read. Every number is what sfcd lets this user
// read; the web judges no permission. A section that fails is null with a
// line in errors, the rest still answers.

const (
	homeAlarmMax       = 10
	homeAlarmWindow    = 24 * time.Hour
	homeCertSoonDays   = 30
	homeMaxPages       = 40
	homeConsensusStale = 60 // seconds without an observation
)

type homeReason struct {
	Node   string `json:"node"`
	Reason string `json:"reason"`
}

type homeNodes struct {
	State       string      `json:"state"`
	Ready       *int        `json:"ready,omitempty"`
	Total       *int        `json:"total,omitempty"`
	Warnings    *int        `json:"warnings,omitempty"`
	FirstReason *homeReason `json:"firstReason,omitempty"`
}

type homeConsensus struct {
	State      string `json:"state"`
	Responding *int   `json:"responding,omitempty"`
	Voters     *int   `json:"voters,omitempty"`
	Leader     string `json:"leader,omitempty"`
	AppliedAt  int64  `json:"appliedAt,omitempty"`
}

type homeResources struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsed    uint64  `json:"memUsed"`
	MemTotal   uint64  `json:"memTotal"`
	Nodes      int     `json:"nodes"`
}

type homeIngress struct {
	State         string  `json:"state"`
	GatewaysReady int     `json:"gatewaysReady"`
	Gateways      int     `json:"gateways"`
	RPS           float64 `json:"rps"`
	ErrorRate     float64 `json:"errorRate"`
	Blocks        int     `json:"blocks"`
}

type homeCertNearest struct {
	Name     string `json:"name"`
	DaysLeft int    `json:"daysLeft"`
}

type homeCertificates struct {
	Nearest      *homeCertNearest `json:"nearest,omitempty"`
	ExpiringSoon int              `json:"expiringSoon"`
}

type homeVPSTop struct {
	Name    string  `json:"name"`
	Percent float64 `json:"percent"`
}

type homeVPS struct {
	State string      `json:"state"`
	Top   *homeVPSTop `json:"top,omitempty"`
}

type homeCluster struct {
	Admin        bool              `json:"admin"`
	Nodes        *homeNodes        `json:"nodes"`
	Consensus    *homeConsensus    `json:"consensus"`
	Resources    *homeResources    `json:"resources"`
	Ingress      *homeIngress      `json:"ingress"`
	Certificates *homeCertificates `json:"certificates"`
	VPS          *homeVPS          `json:"vps"`
}

type homeUse[T any] struct {
	Used  T  `json:"used"`
	Limit *T `json:"limit"`
}

type homeUsage struct {
	CPU    homeUse[float64] `json:"cpu"`
	Memory homeUse[uint64]  `json:"memory"`
	Data   homeUse[uint64]  `json:"data"`
}

type homeChange struct {
	What    string `json:"what"`
	Version uint64 `json:"version"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Failed  bool   `json:"failed,omitempty"`
	At      int64  `json:"at"`
	By      string `json:"by,omitempty"`
}

type homeTenant struct {
	ID         string      `json:"id"`
	Role       string      `json:"role"`
	State      string      `json:"state"`
	Problems   int         `json:"problems"`
	Apps       int         `json:"apps"`
	Containers int         `json:"containers"`
	Usage      *homeUsage  `json:"usage"`
	LastChange *homeChange `json:"lastChange,omitempty"`
}

type homeScope struct {
	Kind   string `json:"kind"`
	Tenant string `json:"tenant,omitempty"`
}

type homeAlarm struct {
	ID    string    `json:"id"`
	Level string    `json:"level"`
	Scope homeScope `json:"scope"`
	Mine  bool      `json:"mine"`
	State string    `json:"state"`
	Title string    `json:"title"`
	Link  string    `json:"link,omitempty"`
	At    int64     `json:"at"`
}

type homeAlarmCounts struct {
	All     int `json:"all"`
	Mine    int `json:"mine"`
	Danger  int `json:"danger"`
	Warning int `json:"warning"`
	Info    int `json:"info"`
}

type homeAlarms struct {
	Items  []homeAlarm     `json:"items"`
	More   int             `json:"more"`
	Mine   int             `json:"mine"`
	Counts homeAlarmCounts `json:"counts"`
}

type homeError struct {
	Section string `json:"section"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// homePreviousLogin: the caller's last successful login before the one
// this session came from, shown on the board for security.
type homePreviousLogin struct {
	At      int64  `json:"at"`
	Address string `json:"address"`
	Client  string `json:"client,omitempty"`
	Method  string `json:"method"`
	Node    string `json:"node"`
}

type homeView struct {
	Cluster       homeCluster        `json:"cluster"`
	Tenants       []homeTenant       `json:"tenants"`
	Alarms        *homeAlarms        `json:"alarms"`
	PreviousLogin *homePreviousLogin `json:"previousLogin"`
	Errors        []homeError        `json:"errors"`
	AsOf          string             `json:"asOf"`
	// Sections names what a ?sections= read answers; absent for all.
	Sections []string `json:"sections,omitempty"`
}

// homePreviousLoginOf picks, from the newest page of the caller's login
// records, the newest successful one that is not this session's. Older
// than one page counts as none.
func homePreviousLoginOf(p sfc.LoginPage, current string) *homePreviousLogin {
	for _, x := range p.Items {
		if !x.OK || x.Session == "" || x.Session == current {
			continue
		}
		l := loginRowOf(x)
		return &homePreviousLogin{At: x.At / 1000, Address: l.Address, Client: l.Client, Method: l.Method, Node: l.Node}
	}
	return nil
}

func homeState(problem bool) string {
	if problem {
		return "problem"
	}
	return "ok"
}

// homeFail records a failed section in errors. A read sfcd denies this user
// leaves the section null without a line; an ended sfcd session fails the
// whole read.
func (s *Server) homeFail(h *homeView, section string, err error) error {
	var me *sfc.Error
	if errors.As(err, &me) && (me.Code == sfc.CodeClosed || me.Code == sfc.CodeSessionExpired || me.Code == sfc.CodeNotLoggedIn) {
		return err
	}
	if errors.As(err, &me) && me.Code == sfc.CodeDenied {
		return nil // not this user's to read: the section stays null
	}
	_, e := s.backendError(nil, err)
	h.Errors = append(h.Errors, homeError{Section: section, Code: e.Code, Message: e.Message})
	return nil
}

// homeMembers: the tenants the caller is a member of (an administrator
// reads every tenant but is shown only the ones they belong to), by name.
func homeMembers(ctx context.Context, c sfc.Conn, user string, admin bool) ([]sfc.TenantView, error) {
	all, err := c.Tenants(ctx)
	if err != nil {
		return nil, err
	}
	var out []sfc.TenantView
	for _, t := range all {
		if admin {
			member, err := isTenantMember(ctx, c, t.ID, user)
			if err != nil {
				return nil, err
			}
			if !member {
				continue
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func isTenantMember(ctx context.Context, c sfc.Conn, tenant, user string) (bool, error) {
	after := ""
	for range homeMaxPages {
		p, err := c.TenantMembers(ctx, tenant, after)
		if err != nil {
			return false, err
		}
		for _, m := range p.Items {
			if m.User == user && !m.Implicit {
				return true, nil
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return false, nil
}

// homeNodeRows: the node rows the caller may see. An administrator reads the
// cluster-wide view; anyone else the nodes their tenants may use.
func homeNodeRows(ctx context.Context, c sfc.Conn, admin bool, tenants []sfc.TenantView) ([]summaryView, error) {
	if admin {
		return nodeSummaries(ctx, c, "")
	}
	seen := map[string]bool{}
	var out []summaryView
	for _, t := range tenants {
		rows, err := nodeSummaries(ctx, c, t.ID)
		if err != nil {
			return nil, err
		}
		for _, n := range rows {
			if !seen[n.Node] {
				seen[n.Node] = true
				out = append(out, n)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	return out, nil
}

func homeNodeTiles(rows []summaryView, admin bool) (*homeNodes, *homeResources) {
	ready, warnings := 0, 0
	var first *homeReason
	res := &homeResources{}
	cpuSum, cpuN := 0.0, 0
	for _, n := range rows {
		if nodeLeft(n.State) {
			continue // a removed node is not counted (qa4: retired jay1 in 4 / 6)
		}
		if n.State == "ready" {
			ready++
		} else {
			warnings++
			if first == nil {
				reason := n.Reason
				if reason == "" {
					reason = n.State
				}
				first = &homeReason{Node: n.Node, Reason: reason}
			}
		}
		res.Nodes++
		if n.CPUPercent != nil {
			cpuSum += *n.CPUPercent
			cpuN++
		}
		if n.MemUsed != nil {
			res.MemUsed += *n.MemUsed
		}
		if n.MemTotal != nil {
			res.MemTotal += *n.MemTotal
		}
	}
	if cpuN > 0 {
		res.CPUPercent = round2(cpuSum / float64(cpuN))
	}
	nodes := &homeNodes{State: homeState(warnings > 0)}
	if admin {
		total := res.Nodes
		nodes.Ready, nodes.Total, nodes.Warnings, nodes.FirstReason = &ready, &total, &warnings, first
	}
	return nodes, res
}

func homeConsensusTile(st sfc.RaftStatus, admin bool, now time.Time) *homeConsensus {
	v := newRaftView(st)
	stale := v.Stale || v.ObservedAt == 0 || now.Unix()-v.ObservedAt > homeConsensusStale
	out := &homeConsensus{State: homeState(!v.QuorumHeld || stale)}
	if admin {
		out.Responding, out.Voters, out.Leader, out.AppliedAt = &v.RespondingVoters, &v.Voters, v.Leader, v.ObservedAt
	}
	return out
}

func homeIngressTile(d *ingressData) *homeIngress {
	out := &homeIngress{}
	var resp [4]uint64
	for i := range d.iv.Mappings {
		if mt := d.metrics[d.iv.Mappings[i].Key]; mt != nil {
			out.RPS += mt.Instance.Rate
			for j := range resp {
				resp[j] += mt.Instance.Responses[j]
			}
		}
	}
	for _, n := range d.iv.Nodes {
		for _, g := range n.Gateways {
			if g.Gateway != sfc.GatewayExternal && g.Gateway != sfc.GatewayLocal {
				continue
			}
			out.Gateways++
			ok := len(g.Listeners) > 0
			for _, l := range g.Listeners {
				if l.Error != "" || !l.Ready {
					ok = false
				}
			}
			if ok {
				out.GatewaysReady++
			}
		}
	}
	for _, b := range d.blocks {
		if b.Active && !b.Removed {
			out.Blocks++
		}
	}
	out.RPS, out.ErrorRate = round2(out.RPS), share5xx(resp)
	out.State = homeState(out.GatewaysReady < out.Gateways)
	return out
}

func homeCertTile(certs []certstore.PublicEntry, now time.Time) *homeCertificates {
	out := &homeCertificates{}
	for _, e := range certs {
		if e.DisabledBy != "" || e.Metadata.NotAfter == 0 {
			continue
		}
		left := int((e.Metadata.NotAfter - now.Unix()) / 86400)
		if left < 0 {
			continue // already over; the certificates screen shows it
		}
		if left <= homeCertSoonDays {
			out.ExpiringSoon++
		}
		if out.Nearest == nil || left < out.Nearest.DaysLeft {
			name := fpHex(e.Metadata.ID)[:12]
			if len(e.Metadata.Hosts) > 0 {
				name = e.Metadata.Hosts[0]
			}
			out.Nearest = &homeCertNearest{Name: name, DaysLeft: left}
		}
	}
	return out
}

func homeVPSTile(st control.VPSStatus, admin bool) *homeVPS {
	var top *homeVPSTop
	problem := false
	for _, v := range st.Servers {
		included := v.IncludedMonthGB
		if included == 0 {
			included = float64(v.IncludedGB)
		}
		if v.CapKRW > 0 && v.SoFarKRW >= v.CapKRW {
			problem = true
		}
		if included <= 0 {
			continue
		}
		p := round2(v.UsedGB / included * 100)
		if p >= 100 {
			problem = true
		}
		if top == nil || p > top.Percent {
			top = &homeVPSTop{Name: string(v.Name), Percent: p}
		}
	}
	out := &homeVPS{State: homeState(problem)}
	if admin {
		out.Top = top
	}
	return out
}

// homeTenantCard reads one tenant's card: apps, tasks, standalones, limits
// and volumes. names maps user IDs to usernames for lastChange.by.
func homeTenantCard(ctx context.Context, c sfc.Conn, t sfc.TenantView, names map[string]string) (homeTenant, error) {
	out := homeTenant{ID: t.ID, Role: string(t.Role)}
	var last *sfc.AppView
	after := ""
	for range homeMaxPages {
		p, err := c.Apps(ctx, t.ID, after)
		if err != nil {
			return out, err
		}
		for i := range p.Items {
			a := &p.Items[i]
			out.Apps++
			if a.Health != "" && a.Health != "healthy" {
				out.Problems++
			}
			if a.Operation.CompletedAt > 0 && (last == nil || a.Operation.CompletedAt > last.Operation.CompletedAt) {
				last = a
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	after = ""
	for range homeMaxPages {
		p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: t.ID}, after)
		if err != nil {
			return out, err
		}
		for _, k := range p.Items {
			if k.Standalone {
				continue // counted with the standalone list below
			}
			out.Containers++
			if k.Desired == "running" && k.Observed != "running" {
				out.Problems++
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	after = ""
	for range homeMaxPages {
		p, err := c.Standalones(ctx, t.ID, after)
		if err != nil {
			return out, err
		}
		out.Containers += len(p.Items)
		if after = p.Next; after == "" {
			break
		}
	}
	usage, err := homeTenantUsage(ctx, c, t.ID)
	if err != nil {
		return out, err
	}
	out.Usage = usage
	out.State = homeState(out.Problems > 0)
	if last != nil {
		by := submitterName(names, last.Operation.Submitter)
		out.LastChange = &homeChange{What: last.App, Version: last.Revision, Kind: "deploy", Status: last.Operation.Status,
			Failed: last.Operation.Failed, At: int64(last.Operation.CompletedAt), By: by}
	}
	return out, nil
}

// homeTenantUsage sums the tenant's per-node limits and reservations, and
// its volumes' sizes. No per-node limit row means no limit (null).
func homeTenantUsage(ctx context.Context, c sfc.Conn, tenant string) (*homeUsage, error) {
	u := &homeUsage{}
	var cpuLimit, memLimit, cpuUsed uint64
	limited := false
	after := ""
	for range homeMaxPages {
		p, err := c.Resources(ctx, tenant, after)
		if err != nil {
			return nil, err
		}
		for _, e := range p.Items {
			if e.Limit != nil && e.Limit.Tenant == tenant {
				limited = true
				cpuLimit += e.Limit.Capacity.CPU
				memLimit += e.Limit.Capacity.Memory
			}
			if e.Reservation != nil && e.Reservation.Tenant == tenant {
				cpuUsed += e.Reservation.Need.CPU
				u.Memory.Used += e.Reservation.Need.Memory
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	u.CPU.Used = round2(float64(cpuUsed) / cpuUnit)
	if limited {
		cl := round2(float64(cpuLimit) / cpuUnit)
		u.CPU.Limit, u.Memory.Limit = &cl, &memLimit
	}
	after = ""
	for range homeMaxPages {
		p, err := c.Volumes(ctx, tenant, after)
		if err != nil {
			return nil, err
		}
		for _, v := range p.Items {
			u.Data.Used += v.CapacityBytes
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return u, nil
}

func homeLevel(severity string) string {
	switch severity {
	case "error", "danger":
		return "danger"
	case "warning":
		return "warning"
	}
	return "info"
}

// homeAlarmsFor: the unread notifications and the last 24 hours', newest
// first, at most homeAlarmMax.
func (s *Server) homeAlarmsFor(user, lang string, now time.Time) (*homeAlarms, error) {
	all, _, err := s.opt.Store.ListNotifications(user, false, 0)
	if err != nil {
		return nil, err
	}
	out := &homeAlarms{Items: []homeAlarm{}}
	for _, n := range all {
		unread := n.ReadAt.IsZero()
		if !unread && now.Sub(n.CreatedAt) > homeAlarmWindow {
			continue
		}
		level := homeLevel(n.Severity)
		out.Counts.All++
		switch level {
		case "danger":
			out.Counts.Danger++
		case "warning":
			out.Counts.Warning++
		default:
			out.Counts.Info++
		}
		if n.Action {
			out.Counts.Mine++
		}
		if len(out.Items) == homeAlarmMax {
			out.More++
			continue
		}
		renderNotice(lang, n)
		a := homeAlarm{ID: n.ID, Level: level, Scope: homeScope{Kind: "cluster"}, Mine: n.Action, State: "read", Title: n.Title, Link: n.Link, At: n.CreatedAt.Unix()}
		if n.Tenant != "" {
			a.Scope = homeScope{Kind: "tenant", Tenant: n.Tenant}
		}
		if unread {
			a.State = "new"
		}
		out.Items = append(out.Items, a)
	}
	out.Mine = out.Counts.Mine
	return out, nil
}

// The sections of GET /home. ?sections=a,b reads only those (the screen
// asks for what a change can have moved); without it, every section.
const (
	homeSecNodes         = "nodes" // cluster.nodes and cluster.resources
	homeSecConsensus     = "consensus"
	homeSecIngress       = "ingress"
	homeSecCertificates  = "certificates"
	homeSecVPS           = "vps"
	homeSecTenants       = "tenants"
	homeSecPreviousLogin = "previousLogin"
	homeSecAlarms        = "alarms"
)

var homeSections = []string{homeSecNodes, homeSecConsensus, homeSecIngress, homeSecCertificates, homeSecVPS, homeSecTenants, homeSecPreviousLogin, homeSecAlarms}

const (
	// homeAtOnce is how many sections read sfcd at the same time.
	homeAtOnce = 4
	// homeSectionWait is the limit of the whole read, and of each section
	// and tenant card within what is left of it: under the 10 s an ingress
	// gives an answer to start in.
	homeSectionWait = 8 * time.Second
)

// homeAsk is what one GET /home reads.
type homeAsk struct {
	sections map[string]bool
	// tenants limits the cards of the tenants section; empty: all of mine.
	tenants []string
}

// homeAskOf reads ?sections and ?tenant. partial is the list of sections
// asked for by name, nil for the whole summary.
func homeAskOf(q url.Values) (ask homeAsk, partial []string) {
	ask.sections = map[string]bool{}
	if !q.Has("sections") {
		for _, sec := range homeSections {
			ask.sections[sec] = true
		}
		return ask, nil
	}
	named := strings.Split(q.Get("sections"), ",")
	partial = []string{}
	for _, sec := range homeSections {
		if slices.Contains(named, sec) {
			ask.sections[sec] = true
			partial = append(partial, sec)
		}
	}
	ask.tenants = q["tenant"]
	return ask, partial
}

// homeJob reads one section and returns how to put it on the answer.
type homeJob struct {
	section string
	run     func(context.Context) (func(*homeView) error, error)
}

// runHomeJobs runs jobs, homeAtOnce at a time, and applies their results in
// order. A job that fails leaves its section null with a line in errors.
func (s *Server) runHomeJobs(ctx context.Context, h *homeView, jobs []homeJob, wait time.Duration) error {
	type result struct {
		apply func(*homeView) error
		err   error
	}
	results := make([]result, len(jobs))
	slots := make(chan struct{}, homeAtOnce)
	var wg sync.WaitGroup
	for i, job := range jobs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			jctx := ctx
			// The tenants job limits each card itself.
			if job.section != homeSecTenants {
				var cancel context.CancelFunc
				jctx, cancel = context.WithTimeout(ctx, wait)
				defer cancel()
			}
			results[i].apply, results[i].err = job.run(jctx)
		})
	}
	wg.Wait()
	for i, r := range results {
		var err error
		if r.err != nil {
			section := jobs[i].section
			switch section {
			case homeSecPreviousLogin, homeSecTenants:
			default:
				section = "cluster." + section
			}
			err = s.homeFail(h, section, r.err)
		} else {
			err = r.apply(h)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// homeMine is homeMembers, limited to only when it names tenants.
func homeMine(ctx context.Context, c sfc.Conn, user string, admin bool, only []string) ([]sfc.TenantView, error) {
	if len(only) == 0 {
		return homeMembers(ctx, c, user, admin)
	}
	all, err := c.Tenants(ctx)
	if err != nil {
		return nil, err
	}
	var out []sfc.TenantView
	for _, t := range all {
		if !slices.Contains(only, t.ID) {
			continue
		}
		if admin {
			member, err := isTenantMember(ctx, c, t.ID, user)
			if err != nil {
				return nil, err
			}
			if !member {
				continue
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Server) homeTenantsJob(c sfc.Conn, tenants []sfc.TenantView) homeJob {
	return homeJob{homeSecTenants, func(ctx context.Context) (func(*homeView) error, error) {
		cards := make([]homeTenant, len(tenants))
		errs := make([]error, len(tenants))
		nctx, cancel := context.WithTimeout(ctx, s.homeWait)
		names := usernames(nctx, c)
		cancel()
		for i, t := range tenants {
			cctx, cancel := context.WithTimeout(ctx, s.homeWait)
			cards[i], errs[i] = homeTenantCard(cctx, c, t, names)
			cancel()
		}
		return func(h *homeView) error {
			for i, t := range tenants {
				card := cards[i]
				if errs[i] != nil {
					if err := s.homeFail(h, "tenants."+t.ID, errs[i]); err != nil {
						return err
					}
					card = homeTenant{ID: t.ID, Role: string(t.Role), State: "problem"}
				}
				h.Tenants = append(h.Tenants, card)
			}
			return nil
		}, nil
	}}
}

// GET /home[?sections=a,b&tenant=t] → {cluster, tenants, alarms,
// previousLogin, errors, asOf, sections?}
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request, ws *webSession) {
	lang := s.requestLang(r, ws)
	ask, partial := homeAskOf(r.URL.Query())
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (homeView, error) {
		now := s.now()
		h := homeView{Tenants: []homeTenant{}, Errors: []homeError{}, Sections: partial}
		// The answer goes out by this end time, with what was read.
		ctx, cancel := context.WithTimeout(ctx, s.homeWait)
		defer cancel()
		admin := ws.user.SystemAdmin
		if who, err := c.Whoami(ctx); err == nil {
			admin = who.User.SystemAdmin
		} else if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return h, err
		}
		h.Cluster.Admin = admin
		// The nodes a non-administrator sees are their tenants'.
		var tenants []sfc.TenantView
		nodesByTenant := ask.sections[homeSecNodes] && !admin
		if ask.sections[homeSecTenants] || nodesByTenant {
			only := ask.tenants
			if nodesByTenant {
				only = nil
			}
			var err error
			tenants, err = homeMine(ctx, c, ws.user.ID, admin, only)
			if err != nil {
				if ask.sections[homeSecTenants] {
					if err := s.homeFail(&h, "tenants", err); err != nil {
						return h, err
					}
				}
				// Without the list the nodes would be counted over none.
				if nodesByTenant {
					delete(ask.sections, homeSecNodes)
					if err := s.homeFail(&h, "cluster.nodes", err); err != nil {
						return h, err
					}
				}
			}
		}
		var jobs []homeJob
		add := func(section string, run func(context.Context) (func(*homeView) error, error)) {
			if ask.sections[section] {
				jobs = append(jobs, homeJob{section, run})
			}
		}
		add(homeSecNodes, func(ctx context.Context) (func(*homeView) error, error) {
			rows, err := homeNodeRows(ctx, c, admin, tenants)
			return func(h *homeView) error {
				h.Cluster.Nodes, h.Cluster.Resources = homeNodeTiles(rows, admin)
				return nil
			}, err
		})
		add(homeSecConsensus, func(ctx context.Context) (func(*homeView) error, error) {
			st, err := c.RaftStatus(ctx)
			return func(h *homeView) error { h.Cluster.Consensus = homeConsensusTile(st, admin, now); return nil }, err
		})
		add(homeSecIngress, func(ctx context.Context) (func(*homeView) error, error) {
			d, err := readIngress(ctx, c, control.IngressQuery{}, true)
			return func(h *homeView) error { h.Cluster.Ingress = homeIngressTile(d); return nil }, err
		})
		add(homeSecCertificates, func(ctx context.Context) (func(*homeView) error, error) {
			certs, err := certAll(ctx, c)
			return func(h *homeView) error { h.Cluster.Certificates = homeCertTile(certs, now); return nil }, err
		})
		add(homeSecVPS, func(ctx context.Context) (func(*homeView) error, error) {
			st, err := c.QueryVPSStatus(ctx)
			return func(h *homeView) error { h.Cluster.VPS = homeVPSTile(st, admin); return nil }, err
		})
		if ask.sections[homeSecTenants] {
			cards := tenants
			if len(ask.tenants) > 0 {
				cards = slices.DeleteFunc(slices.Clone(tenants), func(t sfc.TenantView) bool { return !slices.Contains(ask.tenants, t.ID) })
			}
			jobs = append(jobs, s.homeTenantsJob(c, cards))
		}
		add(homeSecPreviousLogin, func(ctx context.Context) (func(*homeView) error, error) {
			p, err := c.LoginRecords(ctx, "")
			return func(h *homeView) error {
				me, _ := c.Session()
				h.PreviousLogin = homePreviousLoginOf(p, me.ID)
				return nil
			}, err
		})
		if err := s.runHomeJobs(ctx, &h, jobs, s.homeWait); err != nil {
			return h, err
		}
		if ask.sections[homeSecAlarms] {
			if a, err := s.homeAlarmsFor(ws.user.ID, lang, now); err != nil {
				h.Errors = append(h.Errors, homeError{Section: "alarms", Code: "internal", Message: err.Error()})
			} else {
				h.Alarms = a
			}
		}
		h.AsOf = rfc3339(now)
		return h, nil
	})
}
