// SPDX-License-Identifier: Apache-2.0

package exportbundle_test

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// Member virtual-apps is not announced while the export leaves its books out:
// what a cluster could hold would be lost in the move.
func TestVPNBooksAreCarriedBeforeTheyAreAnnounced(t *testing.T) {
	announced := buildinfo.Own.Has(buildinfo.MemberVirtualAppsV1) || buildinfo.Late.Has(buildinfo.MemberVirtualAppsV1)
	for _, book := range []string{"control/virtual-apps", "control/vpn-addresses"} {
		if d := exportbundle.Books[book]; announced && d.Kind == "" {
			t.Errorf("%s is announced and not carried", book)
		}
	}
}
