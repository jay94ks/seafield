// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestWritingUsersCountsOnlyWriters(t *testing.T) {
	us := []resourceUser{
		{Kind: sfc.NetworkUserService},
		{Kind: sfc.NetworkUserService, ReadOnly: true},
		{Kind: sfc.NetworkUserStandalone},
	}
	if n := writingUsers(us); n != 2 {
		t.Fatal(n)
	}
}
