// SPDX-License-Identifier: Apache-2.0

package services

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/miekg/dns"
)

// A query takes its pin and gives it back without copying the managers: the
// bytes it allocates do not grow with what the node holds (cached answers,
// protected zones).
func TestDNSQueryDoesNotCopyTheManagers(t *testing.T) {
	f := settingsServing(t)
	var zones []string
	for i := range 200 {
		zones = append(zones, fmt.Sprintf("z%d.sfc.test.", i))
		f.d.m.cache[dnsCacheKey{Name: fmt.Sprintf("n%d.example.", i)}] = dnsCacheEntry{}
	}
	var err error
	if f.d.m, err = f.d.m.ProtectZones(zones); err != nil {
		t.Fatal(err)
	}
	raw := dnsWire("web.app.sfc.test.", dns.TypeA)
	const rounds = 200
	var before, after runtime.MemStats
	var acquired, released uint64
	for range rounds {
		runtime.ReadMemStats(&before)
		protected, err := f.d.m.ProtectZones(zones)
		if err != nil {
			t.Fatal(err)
		}
		m, d, h, err := f.m.AcquireDNS(f.d.f.c, f.d.f.n, f.d.f.a, protected, "first", "dns", f.d.origin, raw, f.d.clock(200))
		if err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		acquired += after.TotalAlloc - before.TotalAlloc
		proof := settingsUseProof(t, settingsFixture{m: m, d: f.d}, h.Runtime)
		runtime.ReadMemStats(&before)
		if f.m, f.d.m, err = m.ReleaseDNS(d, h, f.d.clock(200), proof); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		released += after.TotalAlloc - before.TotalAlloc
	}
	t.Logf("per query: acquire %d B, release %d B", acquired/rounds, released/rounds)
	if (acquired+released)/rounds > 40<<10 {
		t.Fatal("a query copies the managers again")
	}
}
