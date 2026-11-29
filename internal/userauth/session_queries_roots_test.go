// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// A user change signs its book's root revision from whoami; a book missing
// here falls back to the catalog root and every change to it fails CAS.
func TestWhoamiReportsEveryUserBookRoot(t *testing.T) {
	for _, key := range control.UserBookKeys() {
		if !slices.Contains(whoamiRoots, key) {
			t.Errorf("whoamiRoots lacks %s", key)
		}
	}
}
