// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A virtual apps book that does not read takes down the VPN seats only: no
// entrance is known, and the caller goes on to sync the other L4 seats.
func TestVPNEntrancesOrNone(t *testing.T) {
	want := noEntrances{}
	if got := vpnEntrancesOrNone(func() (tree.VPNEntrances, error) { return want, nil }); got != want {
		t.Fatal("a readable book was not kept")
	}
	// Whatever a failing read returned alongside its error is not used.
	if got := vpnEntrancesOrNone(func() (tree.VPNEntrances, error) { return want, errors.New("x") }); got != nil {
		t.Fatalf("an unreadable book left entrances %v", got)
	}
}

type noEntrances struct{}

func (noEntrances) Entrance(string, string, string) tree.VPNEntrance { return tree.VPNNoApp }
