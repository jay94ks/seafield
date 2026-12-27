// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// TransitPermitsMethod reads the transit permit book from this server's view
// (a committed Raft book), with the nodes that are no longer members marked.
// Only a system administrator reads it: it names the relays of the cluster.
var _ = define(api.TransitPermitsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ control.TransitPermitQuery) (control.TransitPermitPage, string) {
	c, issuer, ok := s.accountCatalog(view, session)
	if !ok {
		return control.TransitPermitPage{}, "unavailable"
	}
	if c.AuthorizeSession(session, s.Policy.Cluster, issuer, time.Now().Unix(), "", access.ManageCluster, "") != nil {
		return control.TransitPermitPage{}, "denied"
	}
	book, err := s.Policy.TransitPermits(view.State)
	if err != nil {
		return control.TransitPermitPage{}, "unavailable"
	}
	dir, err := s.Policy.Members(view.State)
	if err != nil {
		return control.TransitPermitPage{}, "unavailable"
	}
	return control.TransitPermitPageOf(book, func(id string) bool {
		_, ok := dir.Entry(id)
		return !ok || dir.Gone(id)
	}), "ok"
})

// TransitPermits reads the transit permit book.
func (c Client) TransitPermits(ctx context.Context, peer sfcp.Peer, session access.Session) (control.TransitPermitPage, error) {
	page, err := call(ctx, c, peer, session, api.TransitPermitsMethod, control.TransitPermitQuery{})
	if err != nil {
		return control.TransitPermitPage{}, err
	}
	if page.Schema != 1 {
		return control.TransitPermitPage{}, sfcp.ErrFrame
	}
	return page, nil
}
