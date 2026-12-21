// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"testing"
)

// The exportable setting is off until a system administrator turns it on with
// its own CAS, survives both stored forms of the catalog, and a change to the
// value it already has writes nothing.
func TestExportPolicyOffByDefaultAndSurvivesEncoding(t *testing.T) {
	c := enrolled(t)
	if c.Exportable() || c.Export().Revision != 0 {
		t.Fatal("the setting is on before anyone turned it on")
	}
	if _, err := c.SetExportable("missing", 0, true); err == nil {
		t.Fatal("a non-administrator turned it on")
	}
	if _, err := c.SetExportable("admin", 5, true); err != ErrConflict {
		t.Fatalf("a stale expected revision: %v", err)
	}
	same, err := c.SetExportable("admin", 0, false)
	if err != nil || same.Export().Revision != 0 {
		t.Fatalf("turning off what was never on wrote: %v", err)
	}
	on, err := c.SetExportable("admin", 0, true)
	if err != nil || !on.Exportable() || on.Export().Revision != on.Revision() {
		t.Fatalf("turn on: %v", err)
	}
	raw, err := on.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil || !back.Exportable() || back.Export() != on.Export() {
		t.Fatalf("after the record form: %v", err)
	}
	meta, rows, err := on.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if fromRows, err := DecodeRows(meta, rows); err != nil || fromRows.Export() != on.Export() {
		t.Fatalf("after the row form: %v", err)
	}
	if plain, _ := c.Encode(); bytes.Contains(plain, []byte("Export")) {
		t.Fatal("a cluster that never set it changed its checkpoint bytes")
	}
	if again, err := on.SetExportable("admin", on.Export().Revision, true); err != nil || again.Revision() != on.Revision() {
		t.Fatalf("turning on twice wrote: %v", err)
	}
	off, err := on.SetExportable("admin", on.Export().Revision, false)
	if err != nil || off.Exportable() || off.Export().Revision != off.Revision() {
		t.Fatalf("turn off: %v", err)
	}
	if off.Export().Revision <= on.Export().Revision {
		t.Fatal("the revision did not advance")
	}
}
