// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// One peer's TUN path, also one the peer refused, waits for that peer only:
// the pass goes on (lab B5 2026-12-07). Any other cause in the same error
// (also wrapped or joined) is a failure.
func TestOnlyPeerWaits(t *testing.T) {
	wait := &tunnelPeerWait{peer: "177cf3b7", err: fmt.Errorf("%w: no current work key", sfcp.ErrAdmission)}
	open := &tunnelPeerWait{peer: "f2717685", err: fmt.Errorf("%w: waiting for it to open the path", errTunnelPending)}
	unreachable := &sfcp.PeerUnreachableError{Peer: "jay4", Err: errors.New("dial")}
	other := fmt.Errorf("%w: route 10.254.0.2/32", network.ErrKernelOwnership)
	if wait.Error() != "peer 177cf3b7: SFCP identity or purpose denied: no current work key" && !errors.Is(wait, sfcp.ErrAdmission) {
		t.Fatal(wait.Error())
	}
	if !errors.Is(open, errTunnelPending) {
		t.Fatal("lost the pending cause")
	}
	dial := &tunnelPeerWait{peer: "752a458c", err: &sfcp.PeerUnreachableError{Peer: "jay3", Err: errors.New("dial")}}
	late := &tunnelPeerWait{peer: "a5135e5c", err: fmt.Errorf("observe: %w", context.DeadlineExceeded)}
	for _, c := range []struct {
		err  error
		only bool
	}{
		{open, true},
		{errors.Join(open, dial, late), true},
		{errors.Join(nil, errors.Join(open, unreachable)), true},
		{fmt.Errorf("sfc-system: %w", errors.Join(dial, open)), true},
		{nil, false},
		{other, false},
		{wait, true}, // refused: that path only, the others keep applying
		{errors.Join(open, wait), true},
		{errors.Join(open, other), false},
		{fmt.Errorf("x: %w", errors.Join(open, other)), false},
	} {
		if got := onlyPeerWaits(c.err); got != c.only {
			t.Fatal(c.err, got)
		}
	}
}
