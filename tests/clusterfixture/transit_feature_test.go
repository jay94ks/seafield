// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// While one member is an older build, a transit permit is refused before
// anything is written, so every member holds the same state; once all have
// the feature the same grant applies.
func TestTransitPermitNeedsEveryMember(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := NewIsolated(t, ctx, 3, Without("node-2", buildinfo.NetworkTransitV1.String()))
	grant := control.TransitPermitGrant{Relay: "node-0", Members: []string{"node-1", "node-2"}, Rate: 1_000_000, Control: true}

	code, err := c.Try(0, "tp-old", control.GrantTransitPermitAction, 0, grant)
	if err == nil || !strings.Contains(err.Error(), buildinfo.NetworkTransitV1.String()) {
		t.Fatalf("a grant with an older member was not refused for the feature: %v %v", code, err)
	}
	book, err := c.Policy.TransitPermits(c.State())
	if err != nil || book.Revision != 0 {
		t.Fatalf("the refused grant wrote the book: %+v %v", book, err)
	}

	if err := c.Restart(2); err != nil {
		t.Fatal(err)
	}
	c.Wait("the grant to be accepted with every member current", func() bool {
		code, err := c.Try(0, "tp-new", control.GrantTransitPermitAction, 0, grant)
		return err == nil && code == state.Applied
	})
}
