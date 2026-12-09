// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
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

// GET /home → {cluster, tenants, alarms, errors, asOf}
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request, ws *webSession) {
	lang := s.requestLang(r, ws)
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (homeView, error) {
		now := s.now()
		h := homeView{Tenants: []homeTenant{}, Errors: []homeError{}}
		fail := func(section string, err error) error { return s.homeFail(&h, section, err) }
		who, err := c.Whoami(ctx)
		if err != nil {
			return h, err
		}
		admin := who.User.SystemAdmin
		h.Cluster.Admin = admin
		tenants, err := homeMembers(ctx, c, ws.user.ID, admin)
		if err != nil {
			if err := fail("tenants", err); err != nil {
				return h, err
			}
		}
		if rows, err := homeNodeRows(ctx, c, admin, tenants); err != nil {
			if err := fail("cluster.nodes", err); err != nil {
				return h, err
			}
		} else {
			h.Cluster.Nodes, h.Cluster.Resources = homeNodeTiles(rows, admin)
		}
		if st, err := c.RaftStatus(ctx); err != nil {
			if err := fail("cluster.consensus", err); err != nil {
				return h, err
			}
		} else {
			h.Cluster.Consensus = homeConsensusTile(st, admin, now)
		}
		if d, err := readIngress(ctx, c, control.IngressQuery{}, true); err != nil {
			if err := fail("cluster.ingress", err); err != nil {
				return h, err
			}
		} else {
			h.Cluster.Ingress = homeIngressTile(d)
		}
		if certs, err := certAll(ctx, c); err != nil {
			if err := fail("cluster.certificates", err); err != nil {
				return h, err
			}
		} else {
			h.Cluster.Certificates = homeCertTile(certs, now)
		}
		if st, err := c.QueryVPSStatus(ctx); err != nil {
			if err := fail("cluster.vps", err); err != nil {
				return h, err
			}
		} else {
			h.Cluster.VPS = homeVPSTile(st, admin)
		}
		names := usernames(ctx, c)
		for _, t := range tenants {
			card, err := homeTenantCard(ctx, c, t, names)
			if err != nil {
				if err := fail("tenants."+t.ID, err); err != nil {
					return h, err
				}
				card = homeTenant{ID: t.ID, Role: string(t.Role), State: "problem"}
			}
			h.Tenants = append(h.Tenants, card)
		}
		if p, err := c.LoginRecords(ctx, ""); err != nil {
			if err := fail("previousLogin", err); err != nil {
				return h, err
			}
		} else {
			me, _ := c.Session()
			h.PreviousLogin = homePreviousLoginOf(p, me.ID)
		}
		if a, err := s.homeAlarmsFor(ws.user.ID, lang, now); err != nil {
			h.Errors = append(h.Errors, homeError{Section: "alarms", Code: "internal", Message: err.Error()})
		} else {
			h.Alarms = a
		}
		h.AsOf = rfc3339(now)
		return h, nil
	})
}
