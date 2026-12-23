// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// A stop request ends the start's wait for an engine that is not up.
func TestOpenContextStopsWaitingForTheEngine(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	admin, err := identity.Create(filepath.Join(root, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(admin.Private)
	node, err := identity.Create(filepath.Join(root, "node-key"))
	if err != nil {
		t.Fatal(err)
	}
	clear(node.Private)
	c := config.Node{Version: 1, Common: config.Common{}, Modules: map[string]config.Module{"network": {}}}
	c.Node.ID, c.Node.Listen = "node-a", sfcptest.Port(t)
	c.Node.StateDir, c.Node.IdentityDir = filepath.Join(root, "state"), filepath.Join(root, "node-key")
	c.EngineSocket = filepath.Join(root, "sfcd-engine.sock")
	c.EngineAPI = "unix://" + filepath.Join(root, "no-engine.sock")
	if _, err = Initialize(ctx, c, admin.Public, "init-stop-test"); err != nil {
		t.Fatal(err)
	}
	c.Modules["network"] = config.Module{Enabled: true}
	stop, stopNow := context.WithCancel(ctx)
	defer stopNow()
	time.AfterFunc(2*time.Second, stopNow)
	started := time.Now()
	r, err := OpenContext(stop, c)
	if err == nil {
		_ = r.Close()
		t.Fatal("opened without an engine")
	}
	if took := time.Since(started); took > 20*time.Second || stop.Err() == nil {
		t.Fatalf("waited %s after the stop: %v", took, err)
	}
}

// A node with an earlier identity opens that identity's modules during the
// start too; a stop ends the engine wait there as well.
func TestStopEndsTheEngineWaitOfAnEarlierIdentity(t *testing.T) {
	root := t.TempDir()
	old, err := identity.Create(filepath.Join(root, "node-key"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := identity.Create(filepath.Join(root, "current-key"))
	if err != nil {
		t.Fatal(err)
	}
	original := config.Node{Version: 1, Modules: map[string]config.Module{"network": {Enabled: true}}}
	original.Node.ID = "node-a"
	original.Node.StateDir, original.Node.IdentityDir = filepath.Join(root, "state"), filepath.Join(root, "node-key")
	original.EngineAPI = "unix://" + filepath.Join(root, "no-engine.sock")
	record := bootstrap.Record{}
	record.Root.Keys = []lifecycle.IdentityTransition{{Proof: lifecycle.IdentityProof{Operation: "rotation-one", Old: old.Public, New: current.Public}}}
	stop, stopNow := context.WithCancel(t.Context())
	defer stopNow()
	r := &Runtime{Identity: current, controlPolicy: control.Policy{Cluster: [32]byte{1}}}
	r.ctx = stop
	time.AfterFunc(time.Second, stopNow)
	started := time.Now()
	err = r.openHistoricalOwners(original, original, record, nil)
	if err == nil || !strings.Contains(err.Error(), "network module engine") {
		t.Fatal("the earlier identity did not reach the engine wait", err)
	}
	if took := time.Since(started); took > 20*time.Second {
		t.Fatalf("waited %s after the stop: %v", took, err)
	}
}
