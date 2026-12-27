// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The history tab of an app or standalone container (canvas v2
// AppDetailIx): what anyone did to it. Two sources joined newest first:
// the web's ops of every user aimed at it, and sfcd's app revisions (a
// deploy from the CLI or automatic delivery has no web op). A revision
// from a web deploy is the same row as that op. sfcd judges the read: the
// web reads the target from sfcd first and answers nothing when refused.

const (
	historyDefaultLimit = 50
	historyMaxLimit     = 200
	historyMaxPages     = 40
)

type historyResult struct {
	Code string `json:"code,omitempty"`
}

type historyRow struct {
	ID          string         `json:"id"`
	Source      string         `json:"source"` // web / sfcd
	Action      string         `json:"action"`
	State       string         `json:"state"`
	Submitter   string         `json:"submitter,omitempty"`
	SubmittedAt string         `json:"submittedAt"`
	Target      string         `json:"target,omitempty"`
	Version     uint64         `json:"version,omitempty"` // the app revision it made
	Result      *historyResult `json:"result,omitempty"`
	// Earlier marks a row of an earlier tenant of the name.
	Earlier bool `json:"earlierTenant,omitempty"`
	at      time.Time
}

type historyPage struct {
	Items []historyRow `json:"items"`
	Next  string       `json:"next,omitempty"`
}

// appOpMatch: an app's own ops. A deploy names the app bare; the others
// app/<app> or app/<app>/<part>.
func appOpMatch(app string) func(*store.Op) bool {
	return func(o *store.Op) bool {
		if o.Target == app {
			return !strings.HasPrefix(o.Action, "standalone")
		}
		return o.Target == "app/"+app || strings.HasPrefix(o.Target, "app/"+app+"/")
	}
}

// standaloneOpMatch: a standalone container's ops. standalone-up names it
// bare; the others standalone/<name>.
func standaloneOpMatch(name string) func(*store.Op) bool {
	return func(o *store.Op) bool {
		if o.Target == name {
			return o.Action == sfc.ActionStandaloneUp
		}
		return o.Target == "standalone/"+name || strings.HasPrefix(o.Target, "standalone/"+name+"/")
	}
}

func webHistoryRow(o *store.Op) historyRow {
	row := historyRow{ID: o.ID, Source: "web", Action: o.Action, State: o.State, Submitter: o.Username, SubmittedAt: rfc3339(o.SubmittedAt), Target: o.Target, at: o.SubmittedAt}
	if o.ErrorCode != "" {
		row.Result = &historyResult{Code: o.ErrorCode}
	}
	return row
}

// historyCursor: rows strictly older than the cursor's (time, id).
func historyCursor(row historyRow) string {
	return strconv.FormatInt(row.at.UnixNano(), 10) + "." + row.ID
}

func historyAfter(rows []historyRow, cursor string) ([]historyRow, bool) {
	if cursor == "" {
		return rows, true
	}
	ns, id, ok := strings.Cut(cursor, ".")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil {
		return nil, false
	}
	at := time.Unix(0, n)
	for i, r := range rows {
		if r.at.Before(at) || r.at.Equal(at) && r.ID < id {
			return rows[i:], true
		}
	}
	return []historyRow{}, true
}

func (s *Server) writeHistory(w http.ResponseWriter, r *http.Request, ws *webSession, tenant string, match func(*store.Op) bool,
	sfcdRows func(ctx context.Context, c sfc.Conn) ([]sfc.AppRevision, error)) {
	limit := historyDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > historyMaxLimit {
			writeError(w, http.StatusBadRequest, "bad-request", "limit must be 1..200")
			return
		}
		limit = n
	}
	cursor := r.URL.Query().Get("cursor")
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (historyPage, error) {
		revs, err := sfcdRows(ctx, c) // also sfcd's read check
		if err != nil {
			return historyPage{}, err
		}
		ops, err := s.opt.Store.ListTenantOps(tenant, match)
		if err != nil {
			return historyPage{}, err
		}
		since, err := s.opt.Store.TenantSince(tenant)
		if err != nil {
			return historyPage{}, err
		}
		if !ws.user.SystemAdmin {
			ops = slices.DeleteFunc(ops, func(o *store.Op) bool { return o.SubmittedAt.Unix() < since })
		}
		rows := make([]historyRow, 0, len(ops)+len(revs))
		byOperation := map[string]int{}
		for _, o := range ops {
			if o.Deploy != nil && o.Deploy.UploadID != "" {
				byOperation[o.Deploy.UploadID] = len(rows)
			}
			rows = append(rows, webHistoryRow(o))
		}
		var names map[string]string
		for _, v := range revs {
			if i, ok := byOperation[v.Operation]; ok {
				rows[i].Version = v.Version
				continue
			}
			if names == nil {
				names = usernames(ctx, c)
			}
			by := submitterName(names, v.Submitter)
			at := time.Unix(v.AcceptedAt, 0)
			rows = append(rows, historyRow{ID: v.Operation, Source: "sfcd", Action: "deploy", State: strings.ToLower(v.Status), Submitter: by,
				SubmittedAt: rfc3339(at), Version: v.Version, at: at})
		}
		for i := range rows {
			rows[i].Earlier = rows[i].at.Unix() < since
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].at.Equal(rows[j].at) {
				return rows[i].ID > rows[j].ID
			}
			return rows[i].at.After(rows[j].at)
		})
		rest, ok := historyAfter(rows, cursor)
		if !ok {
			return historyPage{}, &httpErr{http.StatusBadRequest, "bad-request", "cursor: not one this list gave"}
		}
		out := historyPage{Items: rest}
		if len(rest) > limit {
			out.Items, out.Next = rest[:limit], historyCursor(rest[limit-1])
		}
		return out, nil
	})
}

// GET /t/{t}/apps/{app}/ops?limit=&cursor= → {items, next?}
func (s *Server) handleAppHistory(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, app := r.PathValue("t"), r.PathValue("app")
	s.writeHistory(w, r, ws, tenant, appOpMatch(app), func(ctx context.Context, c sfc.Conn) ([]sfc.AppRevision, error) {
		var out []sfc.AppRevision
		after := ""
		for range historyMaxPages {
			p, err := c.AppRevisions(ctx, tenant, app, after)
			if err != nil {
				return nil, err
			}
			out = append(out, p.Items...)
			if after = p.Next; after == "" {
				break
			}
		}
		return out, nil
	})
}

// GET /t/{t}/standalone/{name}/ops?limit=&cursor= → {items, next?}. sfcd
// keeps no revision list for a standalone container: the rows are the
// web's, after sfcd lets this user read the container.
func (s *Server) handleStandaloneHistory(w http.ResponseWriter, r *http.Request, ws *webSession) {
	tenant, name := r.PathValue("t"), r.PathValue("name")
	s.writeHistory(w, r, ws, tenant, standaloneOpMatch(name), func(ctx context.Context, c sfc.Conn) ([]sfc.AppRevision, error) {
		_, err := c.Standalone(ctx, tenant, name)
		return nil, err
	})
}
