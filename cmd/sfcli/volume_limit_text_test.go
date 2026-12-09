// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The limits table names whose volume limit applies: the row's own, the
// node-wide one a tenant shares, or none.
func TestVolumeLimitText(t *testing.T) {
	own := control.PublicBackupLimit{Tenant: "vt", Original: &control.OriginalVolumeLimit{Bytes: 60 << 30, Count: 4}, GlobalOriginal: true}
	if space, count := volumeLimitText(own); space != "60GiB" || count != "4" {
		t.Fatal(space, count)
	}
	if space, count := volumeLimitText(control.PublicBackupLimit{Tenant: "vt", GlobalOriginal: true}); space != "node-wide" || count != "node-wide" {
		t.Fatal(space, count)
	}
	if space, _ := volumeLimitText(control.PublicBackupLimit{GlobalOriginal: true}); space != "-" {
		t.Fatal(space)
	}
}
