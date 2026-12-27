// SPDX-License-Identifier: Apache-2.0

package services

import (
	"testing"
	"time"

	"github.com/miekg/dns"
)

// A retired view's hold names the time it can be collected at.
func TestDNSNextHoldIsTheRetiredViewsRemainingTTL(t *testing.T) {
	d := newDNSFixture(t)
	d.cfg.TTL, d.cfg.NegativeTTL = 3, 1
	d = publishDNS(t, d, d.cfg, 190)
	old := d.m.current["first/dns"]
	if wait, ok := d.m.NextHold(d.clock(191)); ok {
		t.Fatal("a current view holds nothing", wait)
	}
	d, h, _ := startDNS(t, d, "web.app.sfc.test.", dns.TypeA, 200)
	cfg := ownDNSConfig(d.cfg)
	cfg.Source++
	cfg.Serial++
	d = publishDNS(t, d, cfg, 201)
	if wait, ok := d.m.NextHold(d.clock(202)); ok {
		t.Fatal("a view with a query running has no time to wait for", wait)
	}
	var err error
	if d.m, err = d.m.Release(h, d.clock(202)); err != nil {
		t.Fatal(err)
	}
	hold := d.m.views[old].Hold
	wait, ok := d.m.NextHold(d.clock(hold.Wall + 1))
	if !ok || wait != 2*time.Second {
		t.Fatal("remaining hold", wait, ok)
	}
	due := d.clock(hold.Wall + 3)
	if _, err = d.m.Collect(old, due); err != nil {
		t.Fatal("not collectable when the wait ends", err)
	}
	if wait, ok = d.m.NextHold(due); ok {
		t.Fatal("an expired hold asks for no wake", wait)
	}
}
