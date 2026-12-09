// SPDX-License-Identifier: Apache-2.0

package expiry

import (
	"testing"
	"time"
)

func TestExpiryLifeExtendAndDestroy(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	e := New(now, 7*24*time.Hour)
	if e.Expired(now) || e.Expired(now.Add(7*24*time.Hour-time.Second)) || !e.Expired(now.Add(7*24*time.Hour)) {
		t.Fatal("life", e)
	}
	e2, ok := e.Extend(now.Add(24 * time.Hour))
	if !ok || !e2.Until.Equal(now.Add(8*24*time.Hour)) {
		t.Fatal("extend", e2)
	}
	if _, ok := e.Extend(now.Add(7 * 24 * time.Hour)); ok {
		t.Fatal("extended after the end of its life")
	}
	if !(Expiry{}).Expired(now) {
		t.Fatal("zero Expiry valid")
	}
}
