// SPDX-License-Identifier: Apache-2.0

package services

import (
	"reflect"
	"testing"

	"github.com/miekg/dns"
)

func cloneDNSConfig(c DNSConfig) DNSConfig { return ownDNSConfig(c) }

// The owner is handed one cached DNSConfig for many queries; the slices in it
// are shared, so no path that reads a config may write into it. This runs
// every path that takes a config (build, publish, settings target, retiring
// build, answer) and compares the config with a copy made before.
func TestDNSConfigIsReadOnlyForTheOwner(t *testing.T) {
	d := newDNSFixture(t)
	cfg := d.cfg
	// Unsorted and duplicated on purpose: the builders sort and compact, and
	// must do it in their own copy.
	cfg.Members = []string{"remote", "lan", "remote"}
	cfg.Names = []DNSName{{"web", "web-six", 3}, {"deep.child", "web-four", 2}, {"web", "web-four", 2}}
	cfg.Records = nil
	want := cloneDNSConfig(cfg)
	check := func(stage string) {
		t.Helper()
		if !reflect.DeepEqual(cfg, want) {
			t.Fatalf("%s changed the config:\n got %+v\nwant %+v", stage, cfg, want)
		}
	}
	d.cfg = cfg
	if _, err := buildDNS(d.f.c, d.f.n, d.f.a, "admin", cfg); err != nil {
		t.Logf("build: %v", err) // the fixture may refuse the extra member; the check is on the input
	}
	check("buildDNS")
	if _, err := buildRetiringDNS(d.f.c, d.f.n, d.f.a, "admin", cfg); err != nil {
		t.Logf("retiring build: %v", err)
	}
	check("buildRetiringDNS")
	if _, err := settingsDNS(d.f.c, d.f.n, d.f.a, "admin", cfg, NativeScope{}); err != nil {
		t.Logf("settings target: %v", err)
	}
	check("settingsDNS")
	d = publishDNS(t, d, cfg, 10)
	check("Prepare and Publish")
	d.cfg = cfg
	d, got := askDNS(t, d, "web.app.sfc.test.", dns.TypeA, 20)
	if got.Response == nil {
		t.Fatal("no answer")
	}
	check("Acquire, Answer and Release")
}
