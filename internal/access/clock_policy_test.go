// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"encoding/json"
	"testing"
)

// The clock skew window is a catalog policy: default 60s without a stored
// policy (no checkpoint bytes change), only a system administrator sets it,
// within 5s–300s, with its own CAS; snapshots and rows keep it; a session
// check uses it.
func TestClockPolicyCASRangeAndRoundTrip(t *testing.T) {
	c := enrolled(t)
	before, _ := c.Encode()
	if bytes.Contains(before, []byte("Clock")) || c.ClockSkew() != 60 || c.Clock() != (ClockPolicy{}) {
		t.Fatal("default clock policy changed checkpoint bytes or window")
	}
	if _, err := c.SetClockSkew("missing", 0, 90); err != ErrDenied {
		t.Fatal("non-admin set the window", err)
	}
	for _, bad := range []int64{0, 4, 301, -60} {
		if _, err := c.SetClockSkew("admin", 0, bad); err != ErrInvalid {
			t.Fatalf("window %d: %v", bad, err)
		}
	}
	n, err := c.SetClockSkew("admin", 0, 90)
	if err != nil || n.ClockSkew() != 90 || n.Clock().Revision != n.Revision() || c.ClockSkew() != 60 {
		t.Fatal("set window", err)
	}
	if _, err = n.SetClockSkew("admin", 0, 120); err != ErrConflict {
		t.Fatal("stale window CAS accepted", err)
	}
	raw, err := n.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(raw)
	if err != nil || restored.Clock() != n.Clock() {
		t.Fatal("snapshot restore", err)
	}
	meta, rows, err := n.Rows()
	if err != nil {
		t.Fatal(err)
	}
	fromRows, err := DecodeRows(meta, rows)
	if err != nil || fromRows.Clock() != n.Clock() {
		t.Fatal("rows restore", err)
	}
	for _, mutate := range []func(*ClockPolicy){func(p *ClockPolicy) { p.Revision = 0 }, func(p *ClockPolicy) { p.Revision = 1 << 40 }, func(p *ClockPolicy) { p.SkewSeconds = 301 }} {
		var record catalogRecord
		_ = json.Unmarshal(raw, &record)
		mutate(record.Clock)
		invalid, _ := json.Marshal(record)
		if _, err := Decode(invalid); err == nil {
			t.Fatalf("invalid stored policy accepted: %+v", *record.Clock)
		}
	}
}

func TestProcessClockSkewIgnoresOutOfRange(t *testing.T) {
	defer SetProcessClockSkew(ClockSkewDefaultSeconds)
	SetProcessClockSkew(10)
	SetProcessClockSkew(1000)
	SetProcessClockSkew(0)
	if ClockSkew() != 10 || !NotAhead(int64(110), 100) || NotAhead(int64(111), 100) {
		t.Fatal(ClockSkew())
	}
}
