// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

func (c *realConn) DNSRecords(ctx context.Context, domain string) (DNSRecordsRead, error) {
	return realCall(ctx, c, "dns-records", func(u userauth.Client, s access.Session) (DNSRecordsRead, error) {
		return u.DNSRecords(ctx, c.peer, s, control.DNSRecordsQuery{Domain: domain})
	})
}

func (c *realConn) PlanDNSRecords(ctx context.Context, action string, change control.DNSRecordsChange, expected uint64) (DNSRecordsPlan, error) {
	return realCall(ctx, c, "dns-records-plan", func(u userauth.Client, s access.Session) (DNSRecordsPlan, error) {
		return u.DNSRecordsPlan(ctx, c.peer, s, control.DNSRecordsPlanQuery{Action: action, Change: change, Expected: expected})
	})
}
