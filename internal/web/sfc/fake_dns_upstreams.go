// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The fake does not model upstream DNS levels (real adapter only, W1.2).

func (c *fakeConn) DNSUpstreams(ctx context.Context, _ control.DNSUpstreamsQuery) (control.DNSUpstreamsView, error) {
	return control.DNSUpstreamsView{}, fail("dns-upstreams", CodeUnsupported, "")
}

func (c *fakeConn) DNSDenyImpact(ctx context.Context, _ control.DNSDenyImpactQuery) (control.DNSDenyImpactReply, error) {
	return control.DNSDenyImpactReply{}, fail("dns-deny-impact", CodeUnsupported, "")
}

func (c *fakeConn) DNSUpstreamStatus(ctx context.Context, _ api.DNSUpstreamStatusQuery) (api.DNSUpstreamStatusReply, error) {
	return api.DNSUpstreamStatusReply{}, fail("dns-upstream-status", CodeUnsupported, "")
}

func (c *fakeConn) DNSUpstreamFailures(ctx context.Context, _ api.DNSUpstreamFailuresQuery) (upstreamlog.Page, error) {
	return upstreamlog.Page{}, fail("dns-upstream-failures", CodeUnsupported, "")
}
