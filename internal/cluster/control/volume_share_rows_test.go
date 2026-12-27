// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestAttachSharesSendsAPresentZero(t *testing.T) {
	shared := volumes.Scope{Tenant: "t", ID: "a", Generation: 2}
	book := VolumeShares{Records: []VolumeShare{{Volume: shared, Mode: VolumeRemoteShared, Revision: 7}}}
	older := shared
	older.Generation = 3
	rows := []VolumeView{{Scope: shared}, {Scope: older}}
	book.AttachShares(rows)
	if rows[0].Mode != VolumeRemoteShared || rows[0].ShareRevision == nil || *rows[0].ShareRevision != 7 {
		t.Fatal("shared row", rows[0])
	}
	if rows[1].Mode != "" || rows[1].ShareRevision == nil || *rows[1].ShareRevision != 0 {
		t.Fatal("a later generation has no setting", rows[1])
	}
}
