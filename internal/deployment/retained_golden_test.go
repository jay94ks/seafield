// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// RetainedNamespaceGolden is the real output of a deploy, a down and a
// retirement of an app with an sfc.vault declaration: the inventory holds a
// retained namespace claim whose receipt the owner node signed. Control tests
// load it, so they exercise the same validation as a live inventory.
type RetainedNamespaceGolden struct {
	Cluster      [32]byte
	Tenant, App  string
	Inventory    []byte
	NamespaceKey string
	Namespace    state.Command
}

// TestWriteRetainedNamespaceGolden regenerates
// internal/cluster/control/testdata/retained-namespace.json:
//
//	SFC_WRITE_GOLDEN=1 go test ./internal/deployment -run TestWriteRetainedNamespaceGolden
func TestWriteRetainedNamespaceGolden(t *testing.T) {
	if os.Getenv("SFC_WRITE_GOLDEN") == "" {
		t.Skip("set SFC_WRITE_GOLDEN=1 to regenerate the control golden")
	}
	// The command actor of the signed origin operation the control test builds
	// (a user key derived from seed 101).
	const submitter = "user/d62f016a1efd1e4fdf793eb42cd84471e1ba9f0cf04d1287b5cc71f616287cb8"
	frozen := frozenCompose(t)
	if frozen.Sfc.Vault == nil {
		t.Fatal("the frozen compose has no vault declaration")
	}
	f := makeFixtureCluster(t, [32]byte{31})
	ctx := contextFor(t, f)
	c := smallCompose(t)
	c.Sfc.Vault = frozen.Sfc.Vault
	b, err := Compile(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewExecution(b, f.c, ctx, "operation", submitter, 1)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := state.New(submitter)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := NewInventory(f.cluster, "tenant", "php-mysql", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	inv, err = inv.Begin(inv.Revision(), f.c, ctx, b, "operation", submitter, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	e, _ = inv.Execution()
	x := &inventoryFixture{executionFixture: &executionFixture{f, b, e, shared, 100}, a: inv}
	x.all()
	var namespace state.Command
	for _, claim := range x.a.Claims() {
		if claim.Step.Kind == "namespace" {
			namespace = claim.Command
		}
	}
	if namespace.Key == "" {
		t.Fatal("the app has no namespace claim")
	}
	x.keep(x.a.Retire(x.a.Revision(), f.c, "alice", "down", submitter, 1, nil, true))
	for {
		r, _ := x.a.Retirement()
		left, progressed := 0, false
		for _, target := range r.Targets {
			if target.Closed {
				continue
			}
			left++
			claim := target.Original
			if !x.a.CanRetire(claim.Step.Key) {
				continue
			}
			if !claim.Step.Retain {
				x.remove(claim.Step.Key)
			} else if claim.Step.Owner == ([32]byte{}) {
				// A namespace has no owner node and so no receipt.
				x.keep(x.a.Retained(x.a.Revision(), claim.Step.Key, nil))
			} else {
				proof := RetainReceipt{Cluster: f.cluster, Retirement: r.ID, StopRevision: r.Revision, Key: claim.Step.Key, Native: claim.Native, Owner: claim.Step.Owner, Command: state.Digest(claim.Command), Generation: claim.Result.Generation, Revision: claim.Result.Revision, Released: true, Stopped: true, Retained: true, Fenced: true}
				owner := f.nb
				if claim.Step.Owner == public(f.na) {
					owner = f.na
				}
				proof.Signature = ed25519.Sign(owner, RetainReceiptBytes(proof))
				x.keep(x.a.Retained(x.a.Revision(), claim.Step.Key, &proof))
			}
			progressed = true
		}
		if left == 0 {
			break
		}
		if !progressed {
			t.Fatal("retirement dependency deadlock", left)
		}
	}
	x.keep(x.a.FinishRetirement(x.a.Revision()))
	retained := false
	for _, claim := range x.a.Claims() {
		retained = retained || claim.Retained && claim.Step.Kind == "namespace" && !claim.Removed
	}
	if !retained {
		t.Fatal("no retained namespace claim after the retirement")
	}
	inventory, err := x.a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(RetainedNamespaceGolden{Cluster: f.cluster, Tenant: "tenant", App: "php-mysql", Inventory: inventory, NamespaceKey: namespace.Key, Namespace: namespace}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("../cluster/control/testdata/retained-namespace.json", append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
