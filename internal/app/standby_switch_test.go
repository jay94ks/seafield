// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodearchive"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

func standbyNode(t *testing.T, standby bool, operation string) config.Node {
	t.Helper()
	root := t.TempDir()
	was := firewall.Real
	firewall.Real = &recordingFirewall{}
	t.Cleanup(func() { firewall.Real = was })
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	c := config.Node{Version: 1, Standby: standby}
	c.Node.ID, c.Node.Listen = "node-0", sfcptest.Port(t)
	c.Node.StateDir, c.Node.IdentityDir = filepath.Join(root, "data"), filepath.Join(root, "data", "identity")
	if _, err = Initialize(context.Background(), c, admin.Public, operation); err != nil {
		t.Fatal(err)
	}
	return c
}

// phaseOf opens the node as it is configured and reads the cluster's record.
func phaseOf(t *testing.T, c config.Node) string {
	t.Helper()
	r, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = r.InstallConfiguration(ctx); err != nil {
		t.Fatal(err)
	}
	phase, err := r.standbyPhase(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return phase
}

// The initialization of a cluster with standby on writes it waiting; one
// without standby writes nothing, so it never waited.
func TestInitializationWritesWaitingOnlyForAStandbyCluster(t *testing.T) {
	if got := phaseOf(t, standbyNode(t, true, "init-waiting")); got != control.StandbyWaiting {
		t.Fatalf("a standby cluster is %q", got)
	}
	if got := phaseOf(t, standbyNode(t, false, "init-plain")); got != "" {
		t.Fatalf("a cluster without standby is %q", got)
	}
}

// A node that leaves standby has the switch in its applied state before any
// start without standby; the marker still says open then (the start itself
// switches it), and a node that has switched asks nothing again.
func TestLeavingStandbyRecordsTheSwitchBeforeTheFirstStart(t *testing.T) {
	c := standbyNode(t, true, "init-leave")
	if r, err := Open(c); err != nil { // the standby start that writes the marker
		t.Fatal(err)
	} else {
		r.Close()
	}
	c.Standby = false
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := LeaveStandby(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := nodearchive.ReadCutover(c.Node.StateDir); got != nodearchive.CutoverOpen {
		t.Fatalf("the marker says %q before the first start", got)
	}
	if got := phaseOf(t, c); got != control.StandbySwitched {
		t.Fatalf("after leaving standby the cluster is %q", got)
	}
	if got, _ := nodearchive.ReadCutover(c.Node.StateDir); got != nodearchive.CutoverSwitched {
		t.Fatalf("the first start left the marker %q", got)
	}
	// Asked again, it opens nothing: a stopped context would fail an open.
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err := LeaveStandby(stopped, c); err != nil {
		t.Fatal("a node that has switched asked again:", err)
	}
}

// A node that never was a standby, or is one, has nothing to record.
func TestLeavingStandbyDoesNothingForANodeThatNeverWaited(t *testing.T) {
	stopped, stop := context.WithCancel(context.Background())
	stop()
	c := standbyNode(t, false, "init-never")
	if err := LeaveStandby(stopped, c); err != nil {
		t.Fatal(err)
	}
	c.Standby = true
	if err := LeaveStandby(stopped, c); err != nil {
		t.Fatal(err)
	}
}

// An empty record is "never waited" only from a state that is current: a node
// whose applied state does not list it yet could simply not have the record.
func TestAnEmptyStandbyRecordCountsOnlyFromACurrentState(t *testing.T) {
	for _, c := range []struct {
		phase   string
		current bool
		settled bool
	}{
		{"", false, false}, {"", true, true},
		{control.StandbyWaiting, false, true}, {control.StandbySwitched, false, true},
	} {
		if got := phaseSettled(c.phase, c.current); got != c.settled {
			t.Errorf("phase %q current %v: settled = %v", c.phase, c.current, got)
		}
	}
	c := standbyNode(t, false, "init-current")
	r, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = r.InstallConfiguration(ctx); err != nil {
		t.Fatal(err)
	}
	if phase, current, err := r.standbyPhaseAt(ctx); err != nil || phase != "" || !current {
		t.Fatalf("an installed member reads phase %q current %v: %v", phase, current, err)
	}
}
