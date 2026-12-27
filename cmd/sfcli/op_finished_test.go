// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"
)

// An operation the server finished says when, in this computer's own zone.
func TestFinishedTextIsLocalTime(t *testing.T) {
	if finishedText(0) != "" {
		t.Fatal("an operation with no end time claimed one")
	}
	at := time.Date(2026, 12, 25, 13, 24, 5, 0, time.Local)
	if got := finishedText(uint64(at.Unix())); got != " (finished 13:24:05)" {
		t.Fatal(got)
	}
}
