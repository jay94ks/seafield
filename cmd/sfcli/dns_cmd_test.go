// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestDNSStatusAndFailuresCommands(t *testing.T) {
	f := newCLIFixture(t)
	var status api.DNSUpstreamStatusReply
	f.json(&status, "dns", "status")
	if len(status.Missing) != 0 {
		t.Fatalf("%+v", status)
	}
	if out := f.run(0, "dns", "status"); !strings.Contains(out, "(none)") {
		t.Fatal(out)
	}
	var page upstreamlog.Page
	f.json(&page, "dns", "failures", "--since", "24h", "--kind", upstreamlog.Timeout)
	if len(page.Items) != 0 || page.Next != "" {
		t.Fatalf("%+v", page)
	}
	f.run(2, "dns", "failures", "--app", "web")
	f.run(2, "dns", "failures", "--kind", "slow")
	f.run(2, "dns", "failures", "--limit", "0")
	f.run(2, "dns", "failures", "--since", "yesterday")
}

func TestDNSStateAndWhen(t *testing.T) {
	for want, s := range map[string]upstreamlog.Status{
		"ok":           {LastOK: 5},
		"failing 3":    {LastOK: 5, Failing: 3},
		"not used yet": {},
	} {
		if got := dnsState(s); got != want {
			t.Errorf("%+v: %q", s, got)
		}
	}
	now := time.UnixMilli(10 * 3600 * 1000)
	if ms, err := dnsWhen("since", "1h", now); err != nil || ms != 9*3600*1000 {
		t.Fatal(ms, err)
	}
	if ms, err := dnsWhen("since", "2026-11-29T00:00:00Z", now); err != nil || ms != time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatal(ms, err)
	}
	if ms, err := dnsWhen("since", "", now); err != nil || ms != 0 {
		t.Fatal(ms, err)
	}
}
