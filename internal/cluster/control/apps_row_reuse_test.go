// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// bookBytes is the apps book the next commit of s would write for a.
func bookBytes(t *testing.T, f *backupCoreFixture, a Apps) []byte {
	t.Helper()
	_, raw, why := f.p.appsCheckpointBody(f.s, a, 0)
	if why != "" {
		t.Fatal(why)
	}
	return raw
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
		for key, e := range a.entries {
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
		_, full, why := f.p.appsCheckpointBody(f.s, a, at)
		appRowReuse = true
		_, got, why2 := f.p.appsCheckpointBody(f.s, a, at)
		if why != "" || why2 != "" || !bytes.Equal(full, got) {
			t.Fatalf("at=%d: reuse changes the book (%q %q)", at, why, why2)
		}
	}
	previous, _ := f.p.readOnlyApps(f.s)
	key := appKey("tenant", "extra-0")
	if _, ok := previous.reusableRow(key, a.entries[key]); !ok {
		t.Fatal("unchanged app row is not reused")
	}
	e := a.entries[key]
	e.LastVersion += 5
	if _, ok := previous.reusableRow(key, e); ok {
		t.Fatal("changed metadata was reused")
	}
	e = a.entries[key]
	e.Origin.RequestID += "x"
	if _, ok := previous.reusableRow(key, e); ok {
		t.Fatal("changed origin was reused")
	}
}

// TestAppsBookPrimedByItsWriter: the book a commit wrote is the one the next
// reader takes from the writer instead of parsing it.
func TestAppsBookPrimedByItsWriter(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	managedDNSTaskCoreBegin(t, f, "extra-0", "10.80.1.3", "x0")
	raw, _, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	pb := primedBooks.Load()
	if pb == nil || !bytes.Equal(pb.raw, raw) {
		t.Fatal("the last written book is not primed")
	}
	disk, rows, ok := decodeAppsBookByRow(raw)
	fresh, freshRows, ok2 := parseAppsBookByRow(raw)
	a, _ := json.Marshal(disk)
	b, _ := json.Marshal(fresh)
	if !ok || !ok2 || !bytes.Equal(a, b) || len(rows) != len(freshRows) || len(rows) != 2 {
		t.Fatal("primed book differs from its parse")
	}
	// Other bytes are parsed, never taken from the primed book.
	other := append(bytes.Clone(raw[:len(raw)-1]), ' ', raw[len(raw)-1])
	if _, _, ok := decodeAppsBookByRow(other); ok {
		t.Fatal("non-canonical bytes accepted")
	}
}
