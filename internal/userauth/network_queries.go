// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) Resources(ctx context.Context, target sfcp.Peer, session access.Session, q api.ResourcesQuery) (api.ResourcesPage, error) {
	page, err := call(ctx, c, target, session, api.ResourcesMethod, q)
	if err == nil && (len(page.Items) > 8 || len(page.Next) > 512 || len(page.Items) == 0 && page.Next != "") {
		return api.ResourcesPage{}, sfcp.ErrFrame
	}
	return page, err
}

func (c Client) NetworkDNSNames(ctx context.Context, target sfcp.Peer, session access.Session, q api.NetworkDNSNamesQuery) (control.NetworkDNSNames, error) {
	return call(ctx, c, target, session, api.NetworkDNSNamesMethod, q)
}

// PublicRead reads one page of a PublicRead method and checks its rows
// against the method, tenant and selectors asked for.
func (c Client) PublicRead(ctx context.Context, target sfcp.Peer, session access.Session, method, tenant string, q control.PublicReadQuery, after string) (control.PublicReadPage, error) {
	m, ok := publicReadMethods[method]
	p := api.PublicReadParams{Tenant: tenant, Query: q, After: after}
	if !ok || !p.ValidFor(method) {
		return control.PublicReadPage{}, sfcp.ErrAdmission
	}
	page, err := call(ctx, c, target, session, m, p)
	if err != nil {
		return control.PublicReadPage{}, err
	}
	if err := verifyPublicReadPage(c.Cluster, method, tenant, q, page); err != nil {
		return control.PublicReadPage{}, err
	}
	return page, nil
}

var (
	// ResourcesMethod: a tenant page needs Read on it, the whole cluster
	// ManageCluster. Managed DNS rows carry their live owner state, checked
	// again against a fresh quorum view.
	_ = define(api.ResourcesMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ResourcesQuery) (api.ResourcesPage, string) {
		catalog, err := s.Policy.Catalog(view.State)
		if err != nil {
			return api.ResourcesPage{}, "unavailable"
		}
		action := access.Read
		if q.Tenant == "" {
			action = access.ManageCluster
		}
		if catalog.AuthorizeSession(session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), time.Now().Unix(), q.Tenant, action, "") != nil {
			return api.ResourcesPage{}, "denied"
		}
		projection, err := s.Policy.BorrowedProjection(view.State)
		if err != nil {
			return api.ResourcesPage{}, "unavailable"
		}
		resources := projection.Resources
		page := api.ResourcesPage{RootRevision: view.State.Object(control.ResourcesKey).Revision, Index: view.State.Index(), Revision: resources.Revision, NetworkRevision: resources.Networks.Revision(), QuotaRevision: resources.Quotas.Revision()}
		if projection.NetworkAuthority != nil {
			page.Items, page.Next, err = resources.Page(catalog, session.User, q.Tenant, q.After, *projection.NetworkAuthority)
		} else {
			page.Items, page.Next, err = resources.Page(catalog, session.User, q.Tenant, q.After)
		}
		if err != nil {
			return api.ResourcesPage{}, "denied"
		}
		if page.Items == nil {
			page.Items = []control.ResourceEntry{}
		}
		if q.Tenant == "" {
			// node-wide limits are on this page only: add each node's budget
			book, err := s.Policy.NodeHardwareBook(view.State)
			if err != nil {
				return api.ResourcesPage{}, "unavailable"
			}
			resources.AttachMemory(page.Items, book)
		}
		if code := s.resourceDNSRead(ctx, view, session, page.Items); code != "ok" {
			return api.ResourcesPage{}, code
		}
		return page, "ok"
	})
	// NetworkDNSNamesMethod: Policy.NetworkDNSNames checks Read on the tenant.
	_ = define(api.NetworkDNSNamesMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.NetworkDNSNamesQuery) (control.NetworkDNSNames, string) {
		names, err := s.Policy.NetworkDNSNames(view.State, session, time.Now().Unix(), q.Tenant, control.NetworkDNSNamesQuery{Network: q.Network})
		if err != nil {
			if errors.Is(err, access.ErrDenied) || errors.Is(err, access.ErrInvalid) {
				return control.NetworkDNSNames{}, "denied"
			}
			return control.NetworkDNSNames{}, "unavailable"
		}
		return names, "ok"
	})
)

// publicReadMethods holds one typed method per control.PublicReadMethod
// name; all share PublicReadParams and control.PublicReadPage, and
// control.Policy.PublicRead authorizes each.
var publicReadMethods = func() map[string]api.Method[api.PublicReadParams, control.PublicReadPage] {
	out := map[string]api.Method[api.PublicReadParams, control.PublicReadPage]{}
	for _, name := range control.PublicReadMethods() {
		out[name] = publicRead(name)
	}
	return out
}()

func publicRead(name string) api.Method[api.PublicReadParams, control.PublicReadPage] {
	// Public reads are served by every member, ingress-only ones too.
	return define(api.Method[api.PublicReadParams, control.PublicReadPage]{Name: name}, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, p api.PublicReadParams) (control.PublicReadPage, string) {
		if !p.ValidFor(name) {
			return control.PublicReadPage{}, "denied"
		}
		return s.publicReadPage(ctx, view, session, name, p)
	})
}
