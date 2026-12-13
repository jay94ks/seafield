// SPDX-License-Identifier: Apache-2.0

package services

import (
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

// A query used to cost three journal saves (pin taken, pin returned, forward
// cache entry); now it costs none. BenchmarkDNSOwnerQueryJournal shows the
// per-query journal cost before (3 x save) and after (3 x keep); the fixture
// needs a *testing.T, so the benchmark runs from a test (go test -v shows it).
func TestDNSOwnerQueryJournalCost(t *testing.T) {
	f := settingsServing(t)
	f.d.m.maxViews = f.m.maxSlots
	root := t.TempDir()
	n, err := network.OpenManager(filepath.Join(root, "network"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	o, err := OpenDNSOwner(filepath.Join(root, "dns"), dnsCrashDBOptions(f, n, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var allocs [2]int64
	for k, mode := range []string{"before-3-saves", "after-keep"} {
		r := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				o.mu.Lock()
				for k := 0; k < 3; k++ {
					if mode == "before-3-saves" {
						if err := o.save(o.settings, o.dns, false); err != nil {
							o.mu.Unlock()
							t.Error(err)
						}
					} else {
						o.keep(o.settings, o.dns)
					}
				}
				o.mu.Unlock()
			}
		})
		allocs[k] = r.AllocedBytesPerOp()
		t.Logf("%s: %d ns/op %d B/op %d allocs/op", mode, r.NsPerOp(), r.AllocedBytesPerOp(), r.AllocsPerOp())
	}
	if allocs[1] != 0 || allocs[0] == 0 {
		t.Fatalf("journal cost per query: before %d B, after %d B", allocs[0], allocs[1])
	}
}
