// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Operations alerts (devel/design/ops-alerts.md, X14): the sfcd events an
// operator must not miss, told to the people of their scope whether or
// not incident response is on. They ride on the incident watcher's
// rounds: the events it reads, and its automation session.

const NotifyOpsAlert = "ops-alert"

const (
	alertNodeDown     = "node-down"
	alertQuorum       = "quorum-degraded"
	alertDiskLow      = "disk-low"
	alertMemoryLow    = "memory-low"
	alertCertExpiring = "certificate-expiring"
	alertCertExpired  = "certificate-expired"
	alertBlind        = "alerts-blind"
	alertStartGaveUp  = "start-gave-up"

	alertScopeCluster = "cluster"
	alertScopeTenant  = "tenant"
	alertScopeApp     = "app"

	opsAlertRepeat      = 24 * time.Hour   // disk/memory still low: told again
	opsAlertQuorumQuiet = 30 * time.Minute // no quorum-degraded for this long: resolved
	// no quorum-degraded for this long and a leader with a quorum: resolved
	opsAlertQuorumSettled = 5 * time.Minute
	opsAlertBlindAfter    = 5 * time.Minute // the watcher not running for this long
	opsAlertCertKeep      = 7 * 24 * time.Hour
	opsAlertCheckEvery    = time.Minute // recovery checks against sfcd
	opsAlertAdminsEvery   = 10 * time.Minute
)

// The events of the `alerts` webhook point (webhook_links.go).
var opsAlertEvents = []string{alertNodeDown, alertQuorum, alertDiskLow, alertMemoryLow, alertCertExpiring, alertCertExpired, alertStartGaveUp, alertBlind}

// opsAlertState is the memory side: when sfcd was last asked.
type opsAlertState struct {
	checked, admins time.Time
	// pendingQuorum is a quorum-degraded event read while the consensus view
	// could not be read: kept, and decided at the next check round (a real
	// quorum loss is exactly when that read fails). viewUnknown is for the
	// log line, written once on entry and once on exit.
	pendingQuorum *webEvent
	viewUnknown   bool
}

// opsAlertEvent opens an alert for an sfcd event read this round.
func (s *Server) opsAlertEvent(ctx context.Context, ws *webSession, e webEvent) {
	at := time.Unix(e.Time, 0)
	switch e.Kind {
	case "node-unreachable":
		if e.Node == "" {
			return
		}
		a := &store.OpsAlert{Key: alertNodeDown + "|" + e.Node, Kind: alertNodeDown, Scope: alertScopeCluster, Node: e.Node, PairID: e.PairID, Detail: e.Detail}
		if s.opsAlertOpen(a, at) {
			a.Apps = s.nodeApps(ctx, ws, e.Node)
			s.opsAlertTell(ctx, ws, a, false)
		}
	case "tunnel-up":
		s.opsAlertsEach(func(a *store.OpsAlert) {
			if a.Kind == alertNodeDown && a.PairID != "" && a.PairID == e.PairID {
				s.opsAlertResolve(ctx, ws, a, at)
			}
		})
	case "quorum-degraded":
		// One node's own view (a node that is starting has no leader yet):
		// not told while the cluster, as sfcd answers, has a leader and a
		// quorum responding.
		// A failed read is "unknown", not "unhealthy": the event waits for the
		// next check round instead of being dropped or opened on a guess.
		healthy, known := s.consensusState(ctx, ws)
		switch {
		case !known:
			ev := e
			s.alerts.pendingQuorum = &ev
		case !healthy:
			s.alerts.pendingQuorum = nil
			s.opsAlertOpenQuorum(ctx, ws, e)
		default:
			s.alerts.pendingQuorum = nil
		}
	case "node-resource-low":
		kind, key := alertMemoryLow, alertMemoryLow+"|"+e.Node
		if e.Resource == "disk" {
			kind, key = alertDiskLow, alertDiskLow+"|"+e.Node+"|"+e.FS
		}
		a := &store.OpsAlert{Key: key, Kind: kind, Scope: alertScopeCluster, Node: e.Node, FS: e.FS, Detail: e.Detail}
		if kind == alertDiskLow {
			a.Mount = s.diskMount(ctx, ws, e.Node, e.FS)
		}
		if s.opsAlertOpen(a, at) {
			s.opsAlertTell(ctx, ws, a, false)
		}
	case "cert-expiring", "cert-expired", "ingress-certificate-missing":
		s.opsAlertCert(ctx, ws, e, at)
	case "task-start-gave-up":
		s.opsAlertGaveUp(ctx, ws, e, at)
	}
}

// opsAlertGaveUp: a container sfcd no longer tries to start. It is told
// whether or not incident response is on.
func (s *Server) opsAlertGaveUp(ctx context.Context, ws *webSession, e webEvent, at time.Time) (opened bool) {
	task, ok := strings.CutPrefix(e.Target, e.Tenant+"/"+e.App+"/")
	if e.Tenant == "" || e.App == "" || !ok {
		return false
	}
	a := &store.OpsAlert{Key: strings.Join([]string{alertStartGaveUp, e.Tenant, e.App, task}, "|"), Kind: alertStartGaveUp, Scope: alertScopeApp,
		Tenant: e.Tenant, App: e.App, Node: e.Node, Task: task, ExitCode: e.ExitCode, Detail: e.Detail}
	if !s.opsAlertOpen(a, at) {
		return false
	}
	s.opsAlertTell(ctx, ws, a, false)
	return true
}

// gaveUpState: whether the container of a start-gave-up alert runs again,
// or is gone (known false when sfcd could not be asked).
func (s *Server) gaveUpState(ctx context.Context, ws *webSession, a *store.OpsAlert) (running, gone, known bool) {
	gone = true
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: a.Tenant, App: a.App}, after)
			if err != nil {
				return err
			}
			for _, t := range p.Items {
				if t.Tenant == a.Tenant && t.App == a.App && t.Service+"/"+t.Instance == a.Task {
					running, gone = t.Observed == "running" && t.Health != "unhealthy", false
					return nil
				}
			}
			if after = p.Next; after == "" {
				return nil
			}
		}
		gone = false
		return nil
	})
	return running, gone && err == nil, err == nil
}

// opsAlertOpen stores a as a new open alert (false when one with its key
// is already open: the same fact is not told twice). A quorum alert only
// moves on.
func (s *Server) opsAlertOpen(a *store.OpsAlert, at time.Time) bool {
	if old, err := s.opt.Store.GetOpsAlert(a.Key); err == nil && old.Open() {
		if old.Kind == alertQuorum && at.After(old.LastAt) {
			old.LastAt = at
			_ = s.opt.Store.PutOpsAlert(old)
		}
		return false
	}
	now := s.now()
	a.OpenedAt, a.NotifiedAt, a.LastAt = now, now, at
	if err := s.opt.Store.PutOpsAlert(a); err != nil {
		s.log.Error("ops alert", "err", err, "key", a.Key)
		return false
	}
	return true
}

// opsAlertResolve resolves an open alert and tells the same people.
func (s *Server) opsAlertResolve(ctx context.Context, ws *webSession, a *store.OpsAlert, at time.Time) {
	if !a.Open() {
		return
	}
	a.ResolvedAt = s.now()
	if err := s.opt.Store.PutOpsAlert(a); err != nil {
		s.log.Error("ops alert", "err", err, "key", a.Key)
		return
	}
	s.opsAlertTell(ctx, ws, a, true)
}

func (s *Server) opsAlertsEach(fn func(*store.OpsAlert)) {
	all, err := s.opt.Store.ListOpsAlerts()
	if err != nil {
		s.log.Error("ops alerts", "err", err)
		return
	}
	for _, a := range all {
		if a.Open() {
			fn(a)
		}
	}
}

// opsAlertCert: an ingress certificate event. Tenant scope for a tenant
// route, app scope for an app's; the notice is the certificate kind, and
// sfcd sends no recovery, so it is told once and kept opsAlertCertKeep.
func (s *Server) opsAlertCert(ctx context.Context, ws *webSession, e webEvent, at time.Time) {
	if e.Ingress == nil || e.Ingress.Host == "" {
		return
	}
	kind := alertCertExpired
	if e.Kind == "cert-expiring" {
		kind = alertCertExpiring
	}
	scope := alertScopeTenant
	switch {
	case e.Tenant == "":
		scope = alertScopeCluster // a cluster route (a cluster app's): administrators only
	case e.App != "":
		scope = alertScopeApp
	}
	a := &store.OpsAlert{Key: strings.Join([]string{kind, e.Tenant, e.App, e.Ingress.RouteID, e.Ingress.Host}, "|"), Kind: kind, Scope: scope,
		Tenant: e.Tenant, App: e.App, Host: e.Ingress.Host, Route: e.Ingress.RouteID, Detail: e.Detail}
	if kind == alertCertExpiring && e.Ingress.Value > 0 {
		a.Days = int((e.Ingress.Value + 86399) / 86400) // "within N days": rounded up (5.9 days left is within 6)
	}
	if s.opsAlertOpen(a, at) {
		s.opsAlertTell(ctx, ws, a, false)
	}
}

// nodeApps: tenant → apps with a task on node (what the automation
// account may see).
func (s *Server) nodeApps(ctx context.Context, ws *webSession, node string) map[string][]string {
	out := map[string][]string{}
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.Tasks(ctx, sfc.TaskFilter{Node: node}, after)
			if err != nil {
				return err
			}
			for _, t := range p.Items {
				if t.Node == node && t.Tenant != "" && t.App != "" && !slices.Contains(out[t.Tenant], t.App) {
					out[t.Tenant] = append(out[t.Tenant], t.App)
				}
			}
			if after = p.Next; after == "" {
				break
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("ops alert: node tasks", "err", err, "node", node)
	}
	for _, apps := range out {
		slices.Sort(apps)
	}
	return out
}

// opsAlertAdmins: the enabled system administrators, from sfcd (kept in
// the meta for when sfcd cannot be asked).
func (s *Server) opsAlertAdmins(ctx context.Context, ws *webSession) []string {
	m, _ := s.opt.Store.GetOpsAlertMeta()
	if ws == nil {
		// sfcd cannot be asked: the list learned last, else whoever is
		// logged in as a system administrator (a fresh web knows no list
		// before its first running round).
		if len(m.Admins) > 0 {
			return m.Admins
		}
		return s.sessions.liveAdmins()
	}
	if s.now().Sub(s.alerts.admins) < opsAlertAdminsEvery && len(m.Admins) > 0 {
		return m.Admins
	}
	var admins []string
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.Users(ctx, after)
			if err != nil {
				return err
			}
			for _, u := range p.Items {
				if u.SystemAdmin && u.Enabled && u.ID != ws.user.ID {
					admins = append(admins, u.ID)
				}
			}
			if after = p.Next; after == "" {
				break
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("ops alert: users", "err", err)
		return m.Admins
	}
	s.alerts.admins = s.now()
	m.Admins = admins
	_ = s.opt.Store.PutOpsAlertMeta(m)
	return admins
}

// tenantManagers: the enabled managers of tenant (viewers are not told:
// they can do nothing about it).
func (s *Server) tenantManagers(ctx context.Context, ws *webSession, tenant string) []string {
	var out []string
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.TenantMembers(ctx, tenant, after)
			if err != nil {
				return err
			}
			for _, m := range p.Items {
				if m.Role == sfc.RoleManager && m.Enabled && m.AccountEnabled {
					out = append(out, m.User)
				}
			}
			if after = p.Next; after == "" {
				break
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("ops alert: tenant managers", "err", err, "tenant", tenant)
	}
	return out
}

// opsAlertTell tells an alert (or its recovery) to the people and the
// webhook links of its scope (design 2.2).
func (s *Server) opsAlertTell(ctx context.Context, ws *webSession, a *store.OpsAlert, recovered bool) {
	admins := s.opsAlertAdmins(ctx, ws)
	cert := a.Kind == alertCertExpiring || a.Kind == alertCertExpired
	kind, sev := NotifyOpsAlert, "error"
	if cert || a.Kind == alertMemoryLow || a.Kind == alertDiskLow {
		sev = "warning"
	}
	if cert {
		kind = NotifyCertificate
	}
	if recovered {
		sev = "info"
	}
	told := map[string]bool{}
	send := func(users []string, tenant string, text *store.NoticeText, link string) {
		for _, u := range users {
			// the automation account reads no notifications
			if ws != nil && u == ws.user.ID || told[u+"|"+tenant] {
				continue
			}
			told[u+"|"+tenant] = true
			s.notify(&store.Notification{User: u, Kind: kind, Severity: sev, Tenant: tenant, Text: text, Link: link, Action: !recovered && a.Kind != alertBlind})
		}
	}
	code := alertTitle(a)
	if recovered {
		code = "ops-alert." + a.Kind
		code += ".recovered"
	}
	args := alertArgs(a)
	switch {
	case cert:
		users := slices.Clone(admins)
		if a.Tenant != "" {
			users = append(users, s.tenantManagers(ctx, ws, a.Tenant)...)
		}
		users = slices.DeleteFunc(users, func(u string) bool { return s.acmeOwnerOf(u, a.Host) })
		send(users, a.Tenant, notice(code, args), "/c/domains/certs")
	case a.Kind == alertNodeDown:
		send(admins, "", notice(code, args), "/c/nodes/"+a.Node)
		for _, t := range sortedKeys(a.Apps) {
			targs := map[string]string{"node": a.Node, "apps": strings.Join(a.Apps[t], ", ")}
			send(s.tenantManagers(ctx, ws, t), t, notice(code+".apps", targs), "/t/"+t+"/apps/"+a.Apps[t][0])
		}
	case a.Kind == alertQuorum:
		send(admins, "", notice(code, args), "/c/nodes/consensus")
	case a.Kind == alertStartGaveUp:
		users := append(slices.Clone(admins), s.tenantManagers(ctx, ws, a.Tenant)...)
		send(users, a.Tenant, notice(code, args), "/t/"+a.Tenant+"/apps/"+a.App)
	case a.Kind == alertBlind:
		send(admins, "", notice(code, args, bodyIf(!recovered, code+".body")...), "/incidents")
	default:
		send(admins, "", notice(code, args), "/c/nodes/"+a.Node)
	}
	s.opsAlertHooks(a, recovered)
}

// alertTitle is the text code of an alert's title.
func alertTitle(a *store.OpsAlert) string {
	// A hand-over taken from the present state has no exit code.
	if a.Kind == alertStartGaveUp && a.ExitCode == nil {
		return "ops-alert.start-gave-up-state"
	}
	return "ops-alert." + a.Kind
}

// alertArgs: the words of an alert's title. A filesystem is named by
// where it is mounted (and its storage roots), not its long ID.
func alertArgs(a *store.OpsAlert) map[string]string {
	fs := a.Mount
	if fs == "" {
		fs = a.FS
		if len(fs) > 12 {
			fs = fs[:12]
		}
	}
	code := "?"
	if a.ExitCode != nil {
		code = strconv.Itoa(*a.ExitCode)
	}
	return map[string]string{"node": a.Node, "fs": fs, "host": a.Host, "tenant": a.Tenant, "app": a.App, "days": strconv.Itoa(a.Days), "task": a.Task, "code": code}
}

// diskMount: where filesystem id is mounted on node, with the storage
// roots on it ("/srv/data (data, archive)"); "" when sfcd does not say.
func (s *Server) diskMount(ctx context.Context, ws *webSession, node, id string) string {
	out := ""
	_ = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.NodeDisks(ctx, "", node, after)
			if err != nil {
				return err
			}
			for _, d := range p.Disks {
				if d.ID != id || d.Mount == "" {
					continue
				}
				out = d.Mount
				if len(d.StorageRoots) > 0 {
					out += " (" + strings.Join(d.StorageRoots, ", ") + ")"
				}
				return nil
			}
			if after = p.Next; after == "" {
				break
			}
		}
		return nil
	})
	return out
}

func sortedKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// acmeOwnerOf: user owns a web ACME certificate that names host (it
// already gets the certificate's own expiry notices).
func (s *Server) acmeOwnerOf(user, host string) bool {
	cs, err := s.opt.Store.ListACMECerts()
	if err != nil {
		return false
	}
	for _, c := range cs {
		if c.OwnerID != user {
			continue
		}
		for _, n := range c.Names {
			if n == host || strings.HasPrefix(n, "*.") && strings.HasSuffix(host, n[1:]) && !strings.Contains(strings.TrimSuffix(host, n[1:]), ".") {
				return true
			}
		}
	}
	return false
}

// opsAlertHooks sends the alert to the `alerts` links of its scope: links
// without a scope get everything; a tenant link the alerts of its tenant
// (node-down: when the tenant had apps there, with only those); an app
// link the alerts of its app.
func (s *Server) opsAlertHooks(a *store.OpsAlert, recovered bool) {
	links, err := s.opt.Store.ListWebhookLinks()
	if err != nil {
		return
	}
	for _, l := range links {
		if l.Point != "alerts" || !slices.Contains(l.Events, a.Kind) {
			continue
		}
		body := map[string]any{"kind": a.Kind, "scope": a.Scope}
		sc := l.Scope
		switch {
		case sc.Tenant == "":
			if a.Node != "" {
				body["node"] = a.Node
			}
			if a.Tenant != "" {
				body["tenant"], body["app"] = a.Tenant, a.App
			}
			if len(a.Apps) > 0 {
				body["apps"] = a.Apps
			}
		case a.Kind == alertNodeDown:
			apps := a.Apps[sc.Tenant]
			if sc.App != "" {
				apps = slices.DeleteFunc(slices.Clone(apps), func(x string) bool { return x != sc.App })
			}
			if len(apps) == 0 {
				continue
			}
			body["scope"], body["node"], body["tenant"], body["apps"] = alertScopeApp, a.Node, sc.Tenant, apps
		case a.Tenant != sc.Tenant || sc.App != "" && a.App != sc.App:
			continue
		default:
			body["tenant"], body["app"] = a.Tenant, a.App
		}
		if a.Host != "" {
			body["host"] = a.Host
		}
		if a.FS != "" {
			body["fs"] = a.FS
		}
		if a.Days > 0 {
			body["days"] = a.Days
		}
		if a.Task != "" {
			body["task"] = a.Task
		}
		if a.ExitCode != nil {
			body["exitCode"] = *a.ExitCode
		}
		if a.Detail != "" {
			body["detail"] = a.Detail
		}
		s.sendAlert(l, a, recovered, body)
	}
}

// sendAlert: the same envelope as ingress links (state firing/recovered,
// the event name with .recovered).
func (s *Server) sendAlert(l *store.WebhookLink, a *store.OpsAlert, recovered bool, body map[string]any) {
	h, err := s.opt.Store.GetWebhook(l.Webhook)
	if err != nil || h.Role != "notify" || !h.Enabled {
		return
	}
	if (a.Kind == alertCertExpiring || a.Kind == alertCertExpired) && s.ingressCertLinked(h.Name, a) {
		return // the same webhook already gets it from its ingress link
	}
	state, event, word := "firing", "alerts."+a.Kind, ph("alerts-event."+a.Kind)
	if recovered {
		state, event, word = "recovered", event+".recovered", with(ph("ingress-event.recovered"), "word", word)
	}
	at := a.OpenedAt
	if recovered {
		at = a.ResolvedAt
	}
	p := map[string]any{"alert": body, "state": state, "observedAt": rfc3339(at), "link": l.ID, "dedupKey": a.Key}
	where := a.Node
	if a.Host != "" {
		where = a.Host
	}
	if where == "" {
		where = "cluster"
	}
	s.sendWebhookLater(h, webhookSend{Point: "alerts", Link: l.ID, Event: event, Payload: p, Summary: with(ph("webhook.summary.alerts", "where", where), "word", word)})
}

// ingressCertLinked: webhook h also has an ingress link that takes
// certificate-expiring for the alert's route.
func (s *Server) ingressCertLinked(webhook string, a *store.OpsAlert) bool {
	links, err := s.opt.Store.ListWebhookLinks()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(links, func(l *store.WebhookLink) bool {
		return l.Webhook == webhook && l.Point == "ingress" && slices.Contains(l.Events, "certificate-expiring") &&
			(l.Scope.Tenant == "" || l.Scope.Tenant == a.Tenant && (l.Scope.App == "" || l.Scope.App == a.App))
	})
}

// opsAlertWatch follows the watcher's state after a round: not running
// for opsAlertBlindAfter (or reading as an account that cannot see the
// cluster events) opens alerts-blind; running again resolves it.
func (s *Server) opsAlertWatch(ctx context.Context, ws *webSession, state string) {
	m, err := s.opt.Store.GetOpsAlertMeta()
	if err != nil {
		return
	}
	now := s.now()
	if state == "running" {
		if !m.NotRunningSince.IsZero() {
			m.NotRunningSince = time.Time{}
			_ = s.opt.Store.PutOpsAlertMeta(m)
		}
		if a, err := s.opt.Store.GetOpsAlert(alertBlind); err == nil && a.Open() {
			s.opsAlertResolve(ctx, ws, a, now)
		}
		return
	}
	if m.NotRunningSince.IsZero() {
		m.NotRunningSince = now
		_ = s.opt.Store.PutOpsAlertMeta(m)
	}
	if now.Sub(m.NotRunningSince) < opsAlertBlindAfter {
		return
	}
	s.opsAlertBlind(ctx, state)
}

// opsAlertBlind opens alerts-blind with why (the watcher's state, or
// "stuck" for a round that has not ended), told to the administrators
// known without sfcd.
func (s *Server) opsAlertBlind(ctx context.Context, why string) {
	a := &store.OpsAlert{Key: alertBlind, Kind: alertBlind, Scope: alertScopeCluster, Detail: why}
	if s.opsAlertOpen(a, s.now()) {
		s.log.Warn("ops alert: alerts blind", "reason", why)
		s.opsAlertTell(ctx, nil, a, false)
	}
}

func (s *Server) opsAlertOpenQuorum(ctx context.Context, ws *webSession, e webEvent) {
	a := &store.OpsAlert{Key: alertQuorum, Kind: alertQuorum, Scope: alertScopeCluster, Node: e.Node, Detail: e.Detail}
	if s.opsAlertOpen(a, time.Unix(e.Time, 0)) {
		s.opsAlertTell(ctx, ws, a, false)
	}
}

// opsAlertPendingQuorum decides a quorum-degraded event that waited for a
// readable consensus view: unhealthy opens it, healthy drops it, unknown keeps
// it until it is older than opsAlertQuorumQuiet.
func (s *Server) opsAlertPendingQuorum(ctx context.Context, ws *webSession, now time.Time) {
	e := s.alerts.pendingQuorum
	if e == nil {
		return
	}
	if now.Sub(time.Unix(e.Time, 0)) > opsAlertQuorumQuiet {
		s.alerts.pendingQuorum = nil
		return
	}
	healthy, known := s.consensusState(ctx, ws)
	if !known {
		return
	}
	s.alerts.pendingQuorum = nil
	if !healthy {
		s.opsAlertOpenQuorum(ctx, ws, *e)
	}
}

// opsAlertCheck looks at the open alerts against sfcd (at most every
// opsAlertCheckEvery): a node that answers again, a quiet quorum, disk
// or memory that is no longer low (or still low a day later), and
// certificate alerts past their keep. It also links an incident that the
// incident response opened for the same node.
func (s *Server) opsAlertCheck(ctx context.Context, ws *webSession) {
	now := s.now()
	if now.Sub(s.alerts.checked) < opsAlertCheckEvery {
		return
	}
	s.alerts.checked = now
	s.opsAlertPendingQuorum(ctx, ws, now)
	var certs map[string]int64 // read once, when a certificate alert is open
	incidents, _ := s.opt.Store.ListIncidents()
	s.opsAlertsEach(func(a *store.OpsAlert) {
		if a.Incident == "" && a.Node != "" {
			for _, in := range incidents {
				if in.Node == a.Node && (in.State == incidentOpen || in.State == incidentMitigating) && alertSignal(a.Kind) == in.Signal {
					a.Incident = in.ID
					_ = s.opt.Store.PutOpsAlert(a)
					break
				}
			}
		}
		switch a.Kind {
		case alertNodeDown:
			switch {
			case s.nodeAnswers(ctx, ws, a.Node):
				s.opsAlertResolve(ctx, ws, a, now)
			case s.nodeGone(ctx, ws, a.Node):
				// removed from the cluster (qa4: a retired node kept the
				// banner): closed without a recovery notice
				a.ResolvedAt = now
				if err := s.opt.Store.PutOpsAlert(a); err != nil {
					s.log.Error("ops alert", "err", err, "key", a.Key)
				}
			}
		case alertQuorum:
			quiet := now.Sub(a.LastAt)
			if quiet >= opsAlertQuorumQuiet || quiet >= opsAlertQuorumSettled && s.consensusHealthy(ctx, ws) {
				s.opsAlertResolve(ctx, ws, a, now)
			}
		case alertDiskLow, alertMemoryLow:
			low, known := s.stillLow(ctx, ws, a)
			switch {
			case known && !low:
				s.opsAlertResolve(ctx, ws, a, now)
			case now.Sub(a.NotifiedAt) >= opsAlertRepeat && (low || !known):
				a.NotifiedAt = now
				_ = s.opt.Store.PutOpsAlert(a)
				s.opsAlertTell(ctx, ws, a, false)
			}
		case alertStartGaveUp:
			switch running, gone, known := s.gaveUpState(ctx, ws, a); {
			case known && running:
				s.opsAlertResolve(ctx, ws, a, now)
			case gone:
				// The app went down or was deployed anew: closed quietly.
				a.ResolvedAt = now
				if err := s.opt.Store.PutOpsAlert(a); err != nil {
					s.log.Error("ops alert", "err", err, "key", a.Key)
				}
			}
		case alertCertExpiring, alertCertExpired:
			// sfcd sends no recovery: the certificate store says.
			if certs == nil {
				certs = s.linkedCerts(ctx, ws)
			}
			notAfter, linked := certFor(certs, a.Host)
			switch {
			case certs[""] == 0 && linked && notAfter-now.Unix() > int64(opsAlertCertKeep/time.Second):
				s.opsAlertResolve(ctx, ws, a, now) // a newer certificate took the host
			case certs[""] == 0 && !linked && a.Kind == alertCertExpiring,
				now.Sub(a.OpenedAt) >= opsAlertCertKeep:
				// The certificate left the host (a route still asking for
				// it is told as missing, its own alert), or kept long
				// enough: closed without a notice.
				a.ResolvedAt = now
				_ = s.opt.Store.PutOpsAlert(a)
			}
		}
	})
}

func alertSignal(kind string) string {
	switch kind {
	case alertNodeDown:
		return "node-unreachable"
	case alertDiskLow, alertMemoryLow:
		return "node-resource-low"
	}
	return ""
}

// certFor: the latest NotAfter of the certificates linked to host,
// exactly or by a one-level wildcard.
func certFor(certs map[string]int64, host string) (int64, bool) {
	v, ok := certs[host]
	if _, rest, cut := strings.Cut(host, "."); cut {
		if w, wok := certs["*."+rest]; wok {
			v, ok = max(v, w), true
		}
	}
	return v, ok
}

// linkedCerts: host (as linked, a wildcard keeps "*.") → the latest
// NotAfter (Unix seconds) of the enabled certificates linked to it. Key "" is 1 when the store could not be
// read (then nothing is concluded).
func (s *Server) linkedCerts(ctx context.Context, ws *webSession) map[string]int64 {
	out := map[string]int64{}
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		all, err := certAll(ctx, c)
		if err != nil {
			return err
		}
		for _, e := range all {
			if e.DisabledBy != "" {
				continue
			}
			for _, l := range e.Links {
				out[l.Host] = max(out[l.Host], e.Metadata.NotAfter)
			}
		}
		return nil
	})
	if err != nil {
		return map[string]int64{"": 1}
	}
	return out
}

// consensusState: sfcd's fresh consensus view has a leader and a quorum of
// voters responding. known is false when the view could not be read: that is
// neither healthy nor unhealthy, and the caller must not act on it.
func (s *Server) consensusState(ctx context.Context, ws *webSession) (healthy, known bool) {
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		st, err := c.RaftStatus(ctx)
		if err != nil {
			return err
		}
		healthy = raftSettled(st)
		return nil
	})
	if err != nil {
		if !s.alerts.viewUnknown {
			s.alerts.viewUnknown = true
			s.log.Info("consensus view not readable; quorum alerts wait for a readable view", "err", err)
		}
		return false, false
	}
	if s.alerts.viewUnknown {
		s.alerts.viewUnknown = false
		s.log.Info("consensus view readable again")
	}
	return healthy, true
}

// consensusHealthy is the settled verdict used to resolve: an unknown view
// does not resolve.
func (s *Server) consensusHealthy(ctx context.Context, ws *webSession) bool {
	healthy, known := s.consensusState(ctx, ws)
	return known && healthy
}

// raftSettled: a leader with a working majority, by sfcd's own verdict
// (api.RaftStatus.QuorumHeld, which covers a follower's view).
func raftSettled(st sfc.RaftStatus) bool {
	return st.Leader != "" && st.QuorumHeld
}

// nodeAnswers: the cluster-wide node summary has a fresh row for node
// that is not unreachable.
func (s *Server) nodeAnswers(ctx context.Context, ws *webSession, node string) bool {
	ok := false
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		p, err := c.NodeSummary(ctx, "", node, "")
		if err != nil {
			return err
		}
		for _, r := range p.Nodes {
			if r.Node == node && !r.Stale && !r.Waiting && r.State != "unreachable" && r.State != "isolated" {
				ok = true
			}
		}
		return nil
	})
	return err == nil && ok
}

// nodeLeft: a member phase or node-summary state of a node that left the
// cluster (sfcd keeps its row for the resources it left behind).
func nodeLeft(state string) bool {
	return state == sfc.NodePhaseRemoved || state == sfc.NodePhaseRetired
}

// nodeGone: node is no longer a cluster member, or its member entry is
// removed or retired.
func (s *Server) nodeGone(ctx context.Context, ws *webSession, node string) bool {
	gone := true
	err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		return eachMember(ctx, c, func(m memberView, _ sfc.MembersPage) bool {
			if m.ID == node && !nodeLeft(m.Phase) {
				gone = false
				return false
			}
			return true
		})
	})
	return err == nil && gone
}

// stillLow: whether the disk (available under a tenth) or memory (used at
// least 90%) is still low, as sfcd's own thresholds; known is false when
// there is no fresh value.
func (s *Server) stillLow(ctx context.Context, ws *webSession, a *store.OpsAlert) (low, known bool) {
	_ = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		if a.Kind == alertDiskLow {
			p, err := c.NodeDisks(ctx, "", a.Node, "")
			if err != nil {
				return err
			}
			for _, d := range p.Disks {
				if d.ID == a.FS && !d.Stale && d.Total != nil && d.Available != nil && *d.Total > 0 {
					low, known = *d.Available < *d.Total/10, true
				}
			}
			return nil
		}
		p, err := c.NodeSummary(ctx, "", a.Node, "")
		if err != nil {
			return err
		}
		for _, r := range p.Nodes {
			if h := r.Admin; r.Node == a.Node && !r.Stale && h != nil && h.Host != nil && h.Host.MemoryUsed != nil && h.Host.MemoryTotal != nil && *h.Host.MemoryTotal > 0 {
				low, known = *h.Host.MemoryUsed >= *h.Host.MemoryTotal-*h.Host.MemoryTotal/10, true
			}
		}
		return nil
	})
	return low, known
}

// GET /ops-alerts (system administrator): the open alerts, for the
// dashboard band, newest first.
func (s *Server) handleOpsAlerts(w http.ResponseWriter, r *http.Request, ws *webSession) {
	if !ws.user.SystemAdmin {
		writeError(w, http.StatusForbidden, "denied", "system administrators only")
		return
	}
	all, err := s.opt.Store.ListOpsAlerts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	lang := s.requestLang(r, ws)
	items := []map[string]any{}
	for _, a := range all {
		if !a.Open() {
			continue
		}
		args := alertArgs(a)
		n := &store.Notification{Text: notice(alertTitle(a), args)}
		renderNotice(lang, n)
		it := map[string]any{"key": a.Key, "kind": a.Kind, "scope": a.Scope, "title": n.Title, "openedAt": rfc3339(a.OpenedAt)}
		for k, v := range map[string]string{"node": a.Node, "fs": a.FS, "mount": a.Mount, "tenant": a.Tenant, "app": a.App, "host": a.Host, "incident": a.Incident, "detail": a.Detail} {
			if v != "" {
				it[k] = v
			}
		}
		if len(a.Apps) > 0 {
			it["apps"] = a.Apps
		}
		items = append(items, it)
	}
	slices.SortFunc(items, func(x, y map[string]any) int { return strings.Compare(y["openedAt"].(string), x["openedAt"].(string)) })
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GET /api/v1/t/{t}/apps/{app}/alerts: the app's open start-gave-up alerts
// for its page. The caller must see the app's containers in sfcd.
func (s *Server) handleAppAlerts(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string][]*store.OpsAlert, error) {
		tenant, app := r.PathValue("t"), r.PathValue("app")
		p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: tenant, App: app}, "")
		if err != nil {
			return nil, err
		}
		out := []*store.OpsAlert{}
		if len(p.Items) > 0 {
			all, err := s.opt.Store.ListOpsAlerts()
			if err != nil {
				return nil, err
			}
			for _, a := range all {
				if a.Open() && a.Kind == alertStartGaveUp && a.Tenant == tenant && a.App == app {
					out = append(out, a)
				}
			}
		}
		return map[string][]*store.OpsAlert{"items": out}, nil
	})
}
