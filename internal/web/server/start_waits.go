// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A start sfcd holds back (wait_for, or an exit check that says wait) is
// handed over by time, which the web counts from the apps' present rows:
//
//   - after startWaitHandOver, a wait for another service hands that
//     service over, unless its app already has an open incident; a wait by
//     an exit check hands the waiting app over, unless the service that did
//     not answer the check already has one.
//   - after startWaitTell, people are told once about the waiting app.
const (
	startWaitHandOver = 10 * time.Minute
	startWaitTell     = 30 * time.Minute
)

// ruleStartWait is the incident rule of a start that waits too long. It is
// not an event kind: the watcher raises it from the rows.
const ruleStartWait = "start-wait-overdue"

// noteStartWait remembers that tenant has a start waiting.
func (s *Server) noteStartWait(tenant string) {
	if tenant == "" {
		return
	}
	if s.startWaits == nil {
		s.startWaits = map[string]bool{}
	}
	s.startWaits[tenant] = true
}

// overdueStart is one hand-over or notice that is due now.
type overdueStart struct {
	app, task, node string
	blocking        bool // others wait for it
	incident        bool
}

func (a overdueStart) alert(tenant string) *store.OpsAlert {
	kind := "waits"
	if a.blocking {
		kind = "blocks"
	}
	return &store.OpsAlert{Key: strings.Join([]string{alertStartWaiting, tenant, a.app, a.task, kind}, "|"), Kind: alertStartWaiting,
		Scope: alertScopeApp, Tenant: tenant, App: a.app, Task: a.task, Node: a.node, Blocking: a.blocking}
}

// startWaitCheck reads the waiting rows of the tenants that have one, hands
// over what is due and closes the alerts of waits that are over (at most
// every opsAlertCheckEvery). When incident response is switched on, the
// check runs at once and raises the incident of each wait that is due, also
// where its alert is already open (without telling people again).
func (s *Server) startWaitCheck(ctx context.Context, ws *webSession, incidentsOff bool, cluster *store.IncidentPolicy, recent *[]store.IncidentSignal) {
	now := s.now()
	switchedOn := !incidentsOff && len(s.startWaitsOff) > 0
	if !switchedOn && now.Sub(s.startWaitsChecked) < opsAlertCheckEvery {
		return
	}
	s.startWaitsChecked = now
	s.opsAlertsEach(func(a *store.OpsAlert) {
		if a.Kind == alertStartWaiting {
			s.noteStartWait(a.Tenant)
		}
	})
	for tenant := range s.startWaits {
		due, held, waiting, err := s.overdueStarts(ctx, ws, tenant, now)
		if err != nil {
			s.log.Warn("incident watcher: waiting starts", "tenant", tenant, "err", err)
			continue
		}
		raise := !incidentsOff && s.startWaitsOff[tenant]
		if incidentsOff {
			if s.startWaitsOff == nil {
				s.startWaitsOff = map[string]bool{}
			}
			s.startWaitsOff[tenant] = true
		} else {
			delete(s.startWaitsOff, tenant)
		}
		done := map[string]bool{} // several rows may wait for one service
		for _, d := range due {
			a := d.alert(tenant)
			opened := s.opsAlertOpen(a, now)
			if opened {
				s.opsAlertTell(ctx, ws, a, false)
			}
			if d.incident && !incidentsOff && (opened || raise) && !done[a.Key] {
				done[a.Key] = true
				sig := store.IncidentSignal{At: now, Kind: ruleStartWait, Scope: alertScopeApp, Tenant: tenant, App: d.app, Node: d.node,
					Target: tenant + "/" + d.app + "/" + d.task}
				*recent = append(*recent, sig)
				s.incidentSignal(ctx, ws, incidentRules[ruleStartWait], sig, 1, cluster, *recent)
			}
		}
		s.opsAlertsEach(func(a *store.OpsAlert) {
			if a.Kind == alertStartWaiting && a.Tenant == tenant && !held[a.Key] {
				s.opsAlertResolve(ctx, ws, a, now)
			}
		})
		if !waiting {
			delete(s.startWaits, tenant)
			delete(s.startWaitsOff, tenant)
		}
	}
}

// overdueStarts is what is due among the waiting rows of tenant, the alert
// keys whose wait is still there (an open one stays open), and whether any
// row waits at all. An open incident of a service only keeps a new alert
// from opening.
func (s *Server) overdueStarts(ctx context.Context, ws *webSession, tenant string, now time.Time) (due []overdueStart, held map[string]bool, waiting bool, err error) {
	open := map[string]bool{} // apps of tenant with an open incident
	all, err := s.opt.Store.ListIncidents()
	if err != nil {
		return nil, nil, false, err
	}
	for _, in := range all {
		// An incident this check raised does not end its own reason.
		if in.Tenant == tenant && in.Signal != ruleStartWait && (in.State == incidentOpen || in.State == incidentMitigating) {
			open[in.App] = true
		}
	}
	err = ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		due, held, waiting = nil, map[string]bool{}, false
		after := ""
		for i := 0; i < incidentMaxPages; i++ {
			p, err := c.Apps(ctx, tenant, after)
			if err != nil {
				return err
			}
			for _, a := range p.Items {
				for _, row := range a.StartTries {
					if row.WaitingSince == 0 || row.Stopped || row.HandedOver {
						continue
					}
					waiting = true
					name, err := taskName(ctx, c, a, row.Task)
					if err != nil {
						return err
					}
					for _, w := range row.Waits {
						if app, service, ok := strings.Cut(w, "/"); ok {
							held[overdueStart{app: app, task: service, blocking: true}.alert(tenant).Key] = true
						}
					}
					if name != "" {
						held[overdueStart{app: a.App, task: name}.alert(tenant).Key] = true
					}
					age := now.Sub(time.Unix(int64(row.WaitingSince), 0))
					if age < startWaitHandOver {
						continue
					}
					if len(row.Waits) > 0 {
						for _, w := range row.Waits {
							app, service, ok := strings.Cut(w, "/")
							if ok && !open[app] {
								due = append(due, overdueStart{app: app, task: service, blocking: true, incident: true})
							}
						}
					} else if app, _, _ := strings.Cut(row.Unanswered, "/"); name != "" && (app == "" || !open[app]) {
						due = append(due, overdueStart{app: a.App, task: name, node: row.Node, incident: true})
					}
					// A wait by an exit check is told at the hand-over, under
					// the same key.
					if age >= startWaitTell && name != "" {
						due = append(due, overdueStart{app: a.App, task: name, node: row.Node})
					}
				}
			}
			if after = p.Next; after == "" {
				break
			}
		}
		return nil
	})
	return due, held, waiting, err
}

// taskName is "service/instance" of an instance of app a ("" when gone).
func taskName(ctx context.Context, c sfc.Conn, a sfc.AppView, instance string) (string, error) {
	after := ""
	for i := 0; i < incidentMaxPages; i++ {
		p, err := c.Tasks(ctx, sfc.TaskFilter{Tenant: a.Tenant, App: a.App}, after)
		if err != nil {
			return "", err
		}
		for _, t := range p.Items {
			if t.Tenant == a.Tenant && t.App == a.App && t.Instance == instance {
				return t.Service + "/" + t.Instance, nil
			}
		}
		if after = p.Next; after == "" {
			break
		}
	}
	return "", nil
}
