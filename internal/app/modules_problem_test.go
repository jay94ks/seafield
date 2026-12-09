// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestPassStepKeepsCause(t *testing.T) {
	if passStep("x", nil) != nil {
		t.Fatal("nil step error must stay nil")
	}
	err := passStep("system-network", reconcile.ErrPending)
	if !errors.Is(err, reconcile.ErrPending) || !strings.HasPrefix(err.Error(), "system-network: ") {
		t.Fatal(err)
	}
}

func TestFailedStepsNamesOnlySteps(t *testing.T) {
	err := errors.Join(passStep("certificates", errors.New("secret detail")), errors.Join(passStep("node-storage", reconcile.ErrPending), passStep("certificates", errors.New("again"))), errors.New("unnamed"))
	if got := failedSteps(err); !slices.Equal(got, []string{"certificates", "node-storage"}) {
		t.Fatal(got)
	}
	if failedSteps(nil) != nil {
		t.Fatal("nil error has steps")
	}
	// One stopped server: every failure only waits for it.
	wait := func(peer string) error {
		return fmt.Errorf("managed TUN sources: peer 225a0f07: %w", &sfcp.PeerUnreachableError{Peer: peer, Err: errors.New("timeout")})
	}
	if peers, only := waitedPeers(errors.Join(passStep("managed", wait("vps1")), passStep("system-network", wait("vps1")))); !only || !slices.Equal(peers, []string{"vps1"}) {
		t.Fatal("peer wait", peers, only)
	}
	if peers, only := waitedPeers(errors.Join(passStep("managed", wait("vps1")), passStep("node-storage", errors.New("disk")))); only || !slices.Equal(peers, []string{"vps1"}) {
		t.Fatal("own failure hidden behind a peer wait", peers, only)
	}
	// lab jay3 (2026-12-01): a TUN path the other side has not opened yet is a
	// wait for that server, so the others are PEER_WAIT, not MODULE_PASS_FAILED.
	tunWait := func(node string, e error) error {
		return fmt.Errorf("managed TUN sources: %w", errors.Join(&tunnelPeerWait{peer: "5b0e7a1a", node: node, err: fmt.Errorf("%w: waiting for it to open the path", errTunnelPending)}, e))
	}
	if peers, only := waitedPeers(passStep("managed", tunWait("jay3", nil))); !only || !slices.Equal(peers, []string{"jay3"}) {
		t.Fatal("TUN path wait", peers, only)
	}
	if _, only := waitedPeers(passStep("managed", tunWait("jay3", errors.New("own TUN")))); only {
		t.Fatal("own failure hidden behind a TUN path wait")
	}
	if _, only := waitedPeers(passStep("managed", tunWait("", nil))); only {
		t.Fatal("a wait for an unnamed peer cannot be reported as PEER_WAIT")
	}
	if peers, only := waitedPeers(nil); only || peers != nil {
		t.Fatal("nil error waits", peers, only)
	}
	var r Runtime
	now := time.UnixMilli(5000)
	r.setModuleErrorLocked(err, now)
	r.setModuleErrorLocked(err, now.Add(time.Minute))
	if !r.moduleErrorSince.Equal(now) {
		t.Fatal("failing stretch restarted", r.moduleErrorSince)
	}
	r.setModuleErrorLocked(nil, now.Add(2*time.Minute))
	if !r.moduleErrorSince.IsZero() {
		t.Fatal("since kept after recovery")
	}
}
