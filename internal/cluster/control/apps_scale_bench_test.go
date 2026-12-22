// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// TestAppEntryCostByAppCount measures what one app report costs while the book
// holds 1, 3 and 6 apps. It logs the numbers; the per-key work (P3) is done
// when the cost no longer grows with the app count.
func TestAppEntryCostByAppCount(t *testing.T) {
	f, keys := hsimComputeFixture(t)
	features, opts := productionFeatures(t, f)
	var first *appRun
	var wrote [1]int
	for n := 1; n <= 6; n++ {
		name := fmt.Sprintf("app-%d", n)
		run := newAppRun(t, f, keys, name)
		doc := strings.Replace(string(hsimComputeDocument(t)), "name: hsim-compute", "name: "+name, 1)
		run.begin([]byte(doc), features, opts)
		if n == 1 {
			f.commitAppApprovals(name, 2)
		}
		if first == nil {
			first = run
		}
		if n == 1 || n == 3 || n == 6 {
			apps, e := first.execution()
			step := e.Steps()[0]
			i, _ := apps.Inventory("tenant", first.app)
			key := first.keys[step.Owner]
			p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), Tenant: "tenant", App: first.app, Operation: e.ActiveOperation(), Key: step.Key, Action: "prepare", Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "scale-prepare", GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true}
			if StageReport(p.Action) {
				p.Stage = f.p.StageDigest(f.s, p.Tenant, p.App, p.Key)
			}
			p.Signature = ed25519.Sign(key, AppProgressBytes(p))
			cmd, err := p.Command()
			if err != nil {
				t.Fatal(err)
			}
			// One report writes the same objects whatever the app count.
			writes, code := f.p.Reduce(f.s, cmd)
			if code != state.Applied {
				t.Fatal("reduce", code)
			}
			if wrote[0] == 0 {
				wrote[0] = len(writes)
			} else if len(writes) != wrote[0] {
				t.Fatalf("apps=%d: a report wrote %d objects, with one app it wrote %d", n, len(writes), wrote[0])
			}
			start := time.Now()
			for range 10 {
				if _, code := f.p.Reduce(f.s, cmd); code != state.Applied {
					t.Fatal("reduce", code)
				}
			}
			t.Logf("apps=%d reduce(prepare)=%v", n, time.Since(start)/10)
			start = time.Now()
			for range 5 {
				if _, err := f.p.Apps(f.s); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("apps=%d p.Apps()=%v", n, time.Since(start)/5)
		}
	}
}
