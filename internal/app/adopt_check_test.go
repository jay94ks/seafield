// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A node asked about itself answers with its own signature, for the new
// cluster and the export the question named, and says why when it cannot look
// (no engine): the answer is a verifiable refusal, not an error.
func TestRequestAdoptCheckLocalIsSignedAndBound(t *testing.T) {
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	cluster := [32]byte{4}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: cluster}}
	q := api.AdoptCheckQuery{Node: "node-a", Native: "sfc-volume-old", Owner: "oldcluster/oldkey", ExportDigest: [32]byte{9}}
	got, err := r.requestAdoptCheck(context.Background(), q, id.Public)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Check
	if adopt.Verify(c) != nil || c.Node != id.Public || c.Cluster != cluster || c.ExportDigest != q.ExportDigest || c.Kind != adopt.KindVolumeManaged || c.Subject != q.Native {
		t.Fatalf("%+v", c)
	}
	if c.Verdict != adopt.VerdictRefused || c.Reason == "" {
		t.Fatalf("a node with no engine said %q", c.Verdict)
	}
	if c.Expect != adopt.VolumeValue(q.Native, q.Owner) {
		t.Fatal("the check expects another volume than the one asked about")
	}
}

// A refusal says why in the log, once per reason: the same reason repeating
// is one line, a different one is another, and the answer is a bare
// admission error that carries no value.
func TestAdoptCheckRefusalIsLoggedOncePerReason(t *testing.T) {
	log := logtest.Start(t)
	for i := 0; i < 5; i++ {
		if err := adoptCheckRefused("asker", "the asking node is not a voter"); !errors.Is(err, sfcp.ErrAdmission) {
			t.Fatal(err)
		}
	}
	_ = adoptCheckRefused("cluster", "the question is for another cluster")
	if n := log.Count("the asking node is not a voter"); n != 1 {
		t.Fatalf("%d lines for one repeated reason", n)
	}
	if n := log.Count("another cluster"); n != 1 {
		t.Fatalf("%d lines for the second reason", n)
	}
}

// The stop question over the real operating system: the old cluster's state
// root with a free lock is stopped, the same root while a process holds its
// lock is refused as running, and the node signs either answer for the new
// cluster and the export the question named. Nothing is created or changed.
func TestAdoptCheckStopQuestionSeesARealLock(t *testing.T) {
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	cluster := [32]byte{4}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: cluster}}
	root := t.TempDir()
	lockPath := filepath.Join(root, "node.lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "old.sock")
	q := api.AdoptCheckQuery{Node: "node-a", ExportDigest: [32]byte{9}, OldRoot: root, OldSockets: []string{sock}}
	ask := func() adopt.Check {
		t.Helper()
		got, err := r.requestAdoptCheck(context.Background(), q, id.Public)
		if err != nil {
			t.Fatal(err)
		}
		c := got.Check
		if adopt.Verify(c) != nil || c.Kind != adopt.KindOldClusterStop || c.Node != id.Public || c.Cluster != cluster || c.ExportDigest != q.ExportDigest || c.Subject != q.OldRoot || c.Expect != adopt.StoppedValue(q.OldRoot, q.OldSockets...) {
			t.Fatalf("%+v", c)
		}
		return c
	}
	if c := ask(); c.Verdict != adopt.VerdictOK {
		t.Fatalf("a stopped old cluster was %q: %s", c.Verdict, c.Reason)
	}
	// The old daemon is running: it holds its lock.
	f, err := os.Open(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if c := ask(); c.Verdict != adopt.VerdictRefused || !strings.HasPrefix(c.Reason, adopt.ReasonRunning) {
		t.Fatalf("a running old cluster was %q: %s", c.Verdict, c.Reason)
	}
	_ = f.Close() // the old daemon stops
	// Its socket answers while it still listens: the signed proof names it.
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if c := ask(); c.Verdict != adopt.VerdictRefused || !strings.HasPrefix(c.Reason, adopt.ReasonRunning) || !slices.Equal(c.Sockets, q.OldSockets) {
		t.Fatalf("a listening old socket was %q: %s %v", c.Verdict, c.Reason, c.Sockets)
	}
	_ = ln.Close()
	_ = os.Remove(sock)
	if c := ask(); c.Verdict != adopt.VerdictOK {
		t.Fatalf("the stopped old cluster was %q again: %s", c.Verdict, c.Reason)
	}
	// A root that is not there is not a stopped cluster.
	q.OldRoot = filepath.Join(root, "missing")
	if c := ask(); c.Verdict != adopt.VerdictRefused || !strings.HasPrefix(c.Reason, adopt.ReasonAbsent) {
		t.Fatalf("an absent root was %q: %s", c.Verdict, c.Reason)
	}
}

// A node in standby answers a volume, directory and stop question with its own
// signed refusal, which the importer reads as "after the switch".
func TestAStandbyNodeAnswersItsChecksWithStandby(t *testing.T) {
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	cluster := [32]byte{4}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: cluster}, standby: true}
	for kind, q := range map[string]api.AdoptCheckQuery{
		adopt.KindVolumeManaged:  {Node: "node-a", Native: "sfc-volume-old", Owner: "old/key", ExportDigest: [32]byte{9}},
		adopt.KindVolumeFixed:    {Node: "node-a", FixedRoot: "hdd", FixedPath: "shop/data", ExportDigest: [32]byte{9}},
		adopt.KindOldClusterStop: {Node: "node-a", OldRoot: "/var/lib/sfc", ExportDigest: [32]byte{9}},
	} {
		got, err := r.requestAdoptCheck(context.Background(), q, id.Public)
		if c := got.Check; err != nil || adopt.Verify(c) != nil || c.Kind != kind || c.Verdict != adopt.VerdictRefused || !strings.HasPrefix(c.Reason, adopt.ReasonStandby+":") {
			t.Fatalf("%s: %+v %v", kind, got.Check, err)
		}
	}
}
