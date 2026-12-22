// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// bookBytes is the apps book the next commit of s would write for a.
func bookBytes(t *testing.T, f *backupCoreFixture, a Apps) []byte {
	t.Helper()
	w, why := f.p.appsCheckpointBody(f.s, a, 0)
	if why != "" {
		t.Fatal(why)
	}
	return w.bytes()
}

// TestAppsRowReuseWritesTheSameBytes: over a sequence of observe commits on a
// book with several apps, the book written with row reuse is byte-identical to
// the book written by a full encode, and untouched apps are really reused.
func TestAppsRowReuseWritesTheSameBytes(t *testing.T) {
	f, o, _ := observedTaskFixture(t, "local")
	for i, ip := range []string{"10.80.1.3", "10.80.1.4", "10.80.1.5"} {
		managedDNSTaskCoreBegin(t, f, fmt.Sprintf("extra-%d", i), ip, fmt.Sprintf("x%d", i))
	}
	execution, _ := func() (interface{ ActiveOperation() string }, bool) {
		a, _ := f.p.Apps(f.s)
		e, ok := a.Execution("tenant", "source-app")
		return e, ok
	}()
	obs := o
	reused := 0
	for i := 0; i < 8; i++ {
		a, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		previous, _ := f.p.readOnlyApps(f.s)
		for key, e := range a.each() {
			if key == appKey("tenant", "source-app") {
				continue
			}
			if _, ok := previous.reusableRow(key, e); ok {
				reused++
			}
		}
		appRowReuse = false
		full := bookBytes(t, f, a)
		appRowReuse = true
		if got := bookBytes(t, f, a); !bytes.Equal(got, full) {
			t.Fatalf("entry %d: reused book differs from a full encode", i)
		}
		inv, _ := a.Inventory("tenant", "source-app")
		obs.Sequence++
		obs.At++
		obs.Healthy = !obs.Healthy
		obs.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(obs))
		r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: "source-app", Operation: execution.ActiveOperation(), Key: obs.Key, Action: "observe", Observation: &obs, Expected: inv.Revision(), At: obs.At, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprint("reuse-", i)}
		r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		var result state.Result
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != state.Applied {
			t.Fatal(i, result, err)
		}
	}
	if reused == 0 {
		t.Fatal("no untouched app row was ever reused")
	}
}

// TestAppsRowReuseGlobalInputs: the signing time is the only input that is not
// part of an entry; the book must not depend on it for unchanged apps. An
// in-place write through a pointer field must stop the reuse of that row.
func TestAppsRowReuseGlobalInputs(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	managedDNSTaskCoreBegin(t, f, "extra-0", "10.80.1.3", "x0")
	a, _ := f.p.Apps(f.s)
	for _, at := range []uint64{0, 1, 1 << 40} {
		appRowReuse = false
		fullBook, why := f.p.appsCheckpointBody(f.s, a, at)
		appRowReuse = true
		gotBook, why2 := f.p.appsCheckpointBody(f.s, a, at)
		if why != "" || why2 != "" || !bytes.Equal(fullBook.bytes(), gotBook.bytes()) {
			t.Fatalf("at=%d: reuse changes the book (%q %q)", at, why, why2)
		}
	}
	previous, _ := f.p.readOnlyApps(f.s)
	key := appKey("tenant", "extra-0")
	if _, ok := previous.reusableRow(key, a.entry(key)); !ok {
		t.Fatal("unchanged app row is not reused")
	}
	e := a.entry(key)
	e.LastVersion += 5
	if _, ok := previous.reusableRow(key, e); ok {
		t.Fatal("changed metadata was reused")
	}
	e = a.entry(key)
	e.Origin.RequestID += "x"
	if _, ok := previous.reusableRow(key, e); ok {
		t.Fatal("changed origin was reused")
	}
}
