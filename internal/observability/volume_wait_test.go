// SPDX-License-Identifier: Apache-2.0

package observability

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVolumeWaits(t *testing.T) {
	// An older reader refuses unknown fields: a report without rows has no
	// trace of them.
	raw, err := json.Marshal(Host{})
	if err != nil || strings.Contains(string(raw), "VolumeWaits") {
		t.Fatalf("empty host carries VolumeWaits: %s %v", raw, err)
	}
	a := VolumeWait{Tenant: "mnn", App: "ex", Task: "web/0", Volume: "v4", Code: VolumeRemoved}
	b := a
	b.Volume, b.Code = "v5", VolumeBack
	if !validVolumeWaits(nil) || !validVolumeWaits([]VolumeWait{a, b}) {
		t.Fatal("valid rows refused")
	}
	missing := VolumeWait{Tenant: "mnn", Volume: "v9", Code: VolumeNoFolder}
	if !validVolumeWaits([]VolumeWait{missing, a}) {
		t.Fatal("missing folder row refused")
	}
	bad := a
	bad.Code = "open /mnt/e3: input/output error"
	for name, rows := range map[string][]VolumeWait{
		"unsorted": {b, a}, "twice": {a, a}, "code": {bad}, "many": make([]VolumeWait, MaxVolumeWaits+1),
	} {
		if validVolumeWaits(rows) {
			t.Fatalf("%s accepted", name)
		}
	}
}
