// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The nodes' upstream DNS status and failure records (upstreamlog). The
// session is admitted here; the nodes answer any member's read
// (dns-upstream-observe).

func dnsObservationCode(err error) string {
	if errors.Is(err, access.ErrDenied) {
		return "denied"
	}
	return "invalid"
}

var (
	_ = define(api.DNSUpstreamStatusMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.DNSUpstreamStatusQuery) (api.DNSUpstreamStatusReply, string) {
		if err := s.Policy.AuthorizeDNSObservation(view.State, session, time.Now().Unix(), q.Tenant); err != nil {
			return api.DNSUpstreamStatusReply{}, dnsObservationCode(err)
		}
		if s.DNSUpstreamStatus == nil {
			return api.DNSUpstreamStatusReply{}, "unavailable"
		}
		out, err := s.DNSUpstreamStatus(ctx, view, q)
		if err != nil {
			return api.DNSUpstreamStatusReply{}, "unavailable"
		}
		if q.Tenant != "" {
			since, err := s.Policy.EarlierTenantSince(view.State, session, time.Now().Unix(), q.Tenant)
			if err != nil {
				return api.DNSUpstreamStatusReply{}, "unavailable"
			}
			for i := range out.Nodes {
				out.Nodes[i].Items = slices.DeleteFunc(out.Nodes[i].Items, func(v upstreamlog.Status) bool { return max(v.LastOK, v.LastFailure) < since*1000 })
			}
		}
		return out, "ok"
	})
	_ = define(api.DNSUpstreamFailuresMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.DNSUpstreamFailuresQuery) (upstreamlog.Page, string) {
		if err := s.Policy.AuthorizeDNSObservation(view.State, session, time.Now().Unix(), q.Tenant); err != nil {
			return upstreamlog.Page{}, dnsObservationCode(err)
		}
		if s.DNSUpstreamFailures == nil {
			return upstreamlog.Page{}, "unavailable"
		}
		out, err := s.DNSUpstreamFailures(ctx, view, q.Log())
		if errors.Is(err, upstreamlog.ErrInvalid) {
			return upstreamlog.Page{}, "invalid"
		}
		if err != nil {
			return upstreamlog.Page{}, "unavailable"
		}
		if q.Tenant != "" {
			since, err := s.Policy.EarlierTenantSince(view.State, session, time.Now().Unix(), q.Tenant)
			if err != nil {
				return upstreamlog.Page{}, "unavailable"
			}
			out.Items = slices.DeleteFunc(out.Items, func(v upstreamlog.Record) bool { return v.At < since*1000 })
		}
		return out, "ok"
	})
)

// DNSUpstreamStatus reads the nodes' upstream DNS status through target.
func (c Client) DNSUpstreamStatus(ctx context.Context, target sfcp.Peer, session access.Session, q api.DNSUpstreamStatusQuery) (api.DNSUpstreamStatusReply, error) {
	return call(ctx, c, target, session, api.DNSUpstreamStatusMethod, q)
}

// DNSUpstreamFailures reads a page of upstream DNS failures through target.
func (c Client) DNSUpstreamFailures(ctx context.Context, target sfcp.Peer, session access.Session, q api.DNSUpstreamFailuresQuery) (upstreamlog.Page, error) {
	r, err := call(ctx, c, target, session, api.DNSUpstreamFailuresMethod, q)
	if err == nil && len(r.Items) > q.Limit {
		return upstreamlog.Page{}, sfcp.ErrFrame
	}
	return r, err
}
