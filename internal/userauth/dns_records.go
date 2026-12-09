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

// The domain records reads (devel/design/dns-records.md): the records of a
// domain with each slot's values, and the plan of a change before signing
// it, so the person sees the DNS_* refusal (the FSM only answers
// ConditionFailed).

var _ = define(api.DNSRecordsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.DNSRecordsQuery) (control.DNSRecordsView, string) {
	v, err := s.Policy.ReadDNSRecords(view.State, session, time.Now().Unix(), q)
	switch {
	case errors.Is(err, access.ErrDenied):
		return control.DNSRecordsView{}, "denied"
	case err != nil:
		return control.DNSRecordsView{}, "invalid"
	}
	return v, "ok"
})

// DNSRecords reads one domain's records (or the summary) through target.
func (c Client) DNSRecords(ctx context.Context, target sfcp.Peer, session access.Session, q control.DNSRecordsQuery) (control.DNSRecordsView, error) {
	return call(ctx, c, target, session, api.DNSRecordsMethod, q)
}

var _ = define(api.DNSRecordsPlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.DNSRecordsPlanQuery) (control.DNSRecordsPlanReply, string) {
	v, err := s.Policy.PlanDNSRecords(view.State, session, time.Now().Unix(), q)
	switch {
	case errors.Is(err, access.ErrDenied):
		return control.DNSRecordsPlanReply{}, "denied"
	case err != nil:
		return control.DNSRecordsPlanReply{}, "invalid"
	}
	return v, "ok"
})

// DNSRecordsPlan plans one domain records change through target.
func (c Client) DNSRecordsPlan(ctx context.Context, target sfcp.Peer, session access.Session, q control.DNSRecordsPlanQuery) (control.DNSRecordsPlanReply, error) {
	return call(ctx, c, target, session, api.DNSRecordsPlanMethod, q)
}
