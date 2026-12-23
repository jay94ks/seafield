// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// EventsMethod reads one page of the event log. A tenant's events need
// Read in it; the cluster-wide log (no tenant) needs ManageCluster.
var _ = define(api.EventsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q eventlog.Query) (eventlog.Page, string) {
	c, issuer, ok := s.accountCatalog(view, session)
	action := access.Read
	if q.Tenant == "" {
		action = access.ManageCluster
	}
	if !ok || c.AuthorizeSession(session, s.Policy.Cluster, issuer, time.Now().Unix(), q.Tenant, action, "") != nil {
		return eventlog.Page{}, "denied"
	}
	return s.eventQuery(ctx, view, session, q)
})

func (s Service) eventQuery(ctx context.Context, view cluster.View, session access.Session, q eventlog.Query) (eventlog.Page, string) {
	if s.EventReader == nil {
		return eventlog.Page{}, "unavailable"
	}
	page, err := s.EventReader(ctx, view, session, q)
	if err == nil {
		return page, "ok"
	}
	code := "unavailable"
	if errors.Is(err, eventlog.ErrCursorExpired) {
		code = "CURSOR_EXPIRED"
	} else if errors.Is(err, access.ErrDenied) || errors.Is(err, access.ErrInvalid) || errors.Is(err, eventlog.ErrInvalid) {
		code = "denied"
	}
	return eventlog.Page{}, code
}

// EventsPage reads one page. A newer sfcd may send events this build does not
// know: a kind it does not know is kept as it is, and an event it cannot read
// is left out with the page marked Incomplete and Gap. Neither fails the page,
// because a follower whose page fails never moves past its cursor.
func (c Client) EventsPage(ctx context.Context, peer sfcp.Peer, session access.Session, q eventlog.Query) (eventlog.Page, error) {
	p, err := call(ctx, c, peer, session, api.EventsMethod, q)
	if err != nil {
		return eventlog.Page{}, err
	}
	return readableEvents(p, q)
}

func readableEvents(p eventlog.Page, q eventlog.Query) (eventlog.Page, error) {
	if p.Schema != 1 || p.Cursor == "" || len(p.Cursor) > 1536 || len(p.Items) > 100 {
		return eventlog.Page{}, sfcp.ErrFrame
	}
	items := make([]eventlog.Item, 0, len(p.Items))
	for _, item := range p.Items {
		if item.ID == "" || item.Cursor == "" || q.Tenant != "" && item.Target.Tenant != q.Tenant || q.App != "" && item.Target.App != q.App {
			return eventlog.Page{}, sfcp.ErrFrame
		}
		if !item.Event.Readable() {
			p.Incomplete, p.Gap = true, true
			continue
		}
		items = append(items, item)
	}
	p.Items = items
	return p, nil
}
