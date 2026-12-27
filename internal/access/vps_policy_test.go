// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"testing"
	"time"
)

func TestVPSCreateTimeout(t *testing.T) {
	c := enrolled(t)
	if c.VPS().CreateWait() != 10*time.Minute {
		t.Fatal("the default is 10 minutes")
	}
	if _, err := c.SetVPSCreateMinutes("missing", 0, 30); err != ErrDenied {
		t.Fatalf("a non-administrator: %v", err)
	}
	if _, err := c.SetVPSCreateMinutes("admin", 5, 30); err != ErrConflict {
		t.Fatalf("a stale expected revision: %v", err)
	}
	if _, err := c.SetVPSCreateMinutes("admin", 0, MaxVPSCreateMinutes+1); err != ErrInvalid {
		t.Fatalf("too long: %v", err)
	}
	if same, err := c.SetVPSCreateMinutes("admin", 0, 0); err != nil || same.VPS().Revision != 0 {
		t.Fatalf("setting the default over nothing wrote: %v", err)
	}
	set, err := c.SetVPSCreateMinutes("admin", 0, 45)
	if err != nil || set.VPS().CreateWait() != 45*time.Minute || set.VPS().Revision != set.Revision() {
		t.Fatalf("set: %v", err)
	}
	back, err := set.SetVPSCreateMinutes("admin", set.VPS().Revision, 0)
	if err != nil || back.VPS().CreateWait() != 10*time.Minute {
		t.Fatalf("back to the default: %v", err)
	}
	// Stored only once set, and kept by both stored forms.
	if plain, _ := c.Encode(); bytes.Contains(plain, []byte("VPS")) {
		t.Fatal("a cluster that never set it changed its checkpoint bytes")
	}
	raw, err := set.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decode(raw); err != nil || got.VPS() != set.VPS() {
		t.Fatalf("after the record form: %v", err)
	}
	meta, rows, err := set.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeRows(meta, rows); err != nil || got.VPS() != set.VPS() {
		t.Fatalf("after the row form: %v", err)
	}
}
