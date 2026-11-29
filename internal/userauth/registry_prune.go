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

	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
)

var (
	_ = define(api.RegistryPrunePreviewMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RegistryPrunePreviewQuery) (control.RegistryPruneView, string) {
		if !s.mayAny(view, session, q.Tenant, access.ManageRegistry) {
			return control.RegistryPruneView{}, "denied"
		}
		return s.registryPrune(ctx, view, session, q.RegistryPruneQuery, false)
	})
	_ = define(api.RegistryPruneResultsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RegistryPruneResultsQuery) (control.RegistryPruneView, string) {
		if !s.mayAny(view, session, q.Tenant, access.ManageRegistry, access.Read) {
			return control.RegistryPruneView{}, "denied"
		}
		return s.registryPrune(ctx, view, session, q.RegistryPruneQuery, true)
	})
)

// registryPrune reads the registry, then checks the read again on a fresh
// view before it answers.
func (s Service) registryPrune(ctx context.Context, view cluster.View, session access.Session, q api.RegistryPruneQuery, results bool) (control.RegistryPruneView, string) {
	var zero control.RegistryPruneView
	if s.RegistryPrune == nil {
		return zero, "unavailable"
	}
	read, err := s.Policy.RegistryPruneRead(view.State, session, time.Now().Unix(), q.Tenant, q.Query, q.After, results)
	if err != nil {
		return zero, registryPruneCode(err)
	}
	out, err := s.RegistryPrune(ctx, read, results)
	if err != nil {
		return zero, registryPruneCode(err)
	}
	if !out.Valid(read, results) {
		return zero, "unavailable"
	}
	latest, err := s.Engine.Read(ctx, true)
	if err != nil || latest.Local {
		return zero, "unavailable"
	}
	current, err := s.Policy.CurrentRegistryPruneRead(latest.State, read, time.Now().Unix(), results)
	if err != nil {
		return zero, registryPruneCode(err)
	}
	if !out.Valid(current, results) {
		return zero, "denied"
	}
	return out, "ok"
}

func registryPruneCode(err error) string {
	if errors.Is(err, registryclient.ErrCatalogueChanged) {
		return "conflict"
	}
	return errorCode(err)
}

func (c Client) RegistryPrune(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.RegistryPruneQuery, after string, results bool) (control.RegistryPruneView, error) {
	query := api.RegistryPruneQuery{Tenant: tenant, Query: q, After: after}
	var view control.RegistryPruneView
	var err error
	if results {
		view, err = call(ctx, c, peer, session, api.RegistryPruneResultsMethod, api.RegistryPruneResultsQuery{RegistryPruneQuery: query})
	} else {
		view, err = call(ctx, c, peer, session, api.RegistryPrunePreviewMethod, api.RegistryPrunePreviewQuery{RegistryPruneQuery: query})
	}
	if err == nil && !view.ValidQuery(c.Cluster, tenant, q, after, results) {
		return control.RegistryPruneView{}, sfcp.ErrFrame
	}
	return view, err
}
