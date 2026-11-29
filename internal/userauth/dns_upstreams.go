// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.DNSUpstreamsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.DNSUpstreamsQuery) (control.DNSUpstreamsView, string) {
	v, err := s.Policy.ReadDNSUpstreams(view.State, session, time.Now().Unix(), q)
	if errors.Is(err, access.ErrDenied) {
		return control.DNSUpstreamsView{}, "denied"
	}
	if err != nil {
		return control.DNSUpstreamsView{}, "invalid"
	}
	return v, "ok"
})

var _ = define(api.DNSDenyImpactMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.DNSDenyImpactQuery) (control.DNSDenyImpactReply, string) {
	v, err := s.Policy.ReadDNSDenyImpact(view.State, session, time.Now().Unix(), q)
	switch {
	case errors.Is(err, access.ErrDenied):
		return control.DNSDenyImpactReply{}, "denied"
	case err != nil:
		return control.DNSDenyImpactReply{}, "invalid"
	}
	return v, "ok"
})

// DNSUpstreams reads one upstream DNS level through target.
func (c Client) DNSUpstreams(ctx context.Context, target sfcp.Peer, session access.Session, q control.DNSUpstreamsQuery) (control.DNSUpstreamsView, error) {
	r, err := call(ctx, c, target, session, api.DNSUpstreamsMethod, q)
	if err == nil && !r.Valid() {
		return control.DNSUpstreamsView{}, sfcp.ErrFrame
	}
	return r, err
}

// DNSDenyImpact asks what a new deny entry would drop, through target.
func (c Client) DNSDenyImpact(ctx context.Context, target sfcp.Peer, session access.Session, q control.DNSDenyImpactQuery) (control.DNSDenyImpactReply, error) {
	return call(ctx, c, target, session, api.DNSDenyImpactMethod, q)
}
