// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

func TestObservationNeedsWriteOnlyOnFactChange(t *testing.T) {
	stored := deployment.Observation{Sequence: 3, At: 100, Facts: true}
	same := stored
	same.Sequence, same.At = 4, 130
	if observationNeedsWrite(&stored, same) {
		t.Fatal("an unchanged fact with newer time and sequence must renew, not write")
	}
	if !observationNeedsWrite(nil, same) {
		t.Fatal("no stored observation must write")
	}
	expired := stored
	expired.Expired = true
	if !observationNeedsWrite(&expired, same) {
		t.Fatal("an expired observation must be written back")
	}
	old := same
	old.Sequence = 2
	if !observationNeedsWrite(&stored, old) {
		t.Fatal("a stale sequence must not renew")
	}
}

// A checker that stops running while renewals continue: the verdict is
// renewed while valid, becomes "unknown" exactly once when it lapses, and the
// repeated unknown reports are renewals again.
func TestHungCheckerWritesUnknownOnce(t *testing.T) {
	obs := func(seq, at uint64, c deployment.AppCheckResult) deployment.Observation {
		c = factAppChecks(c, at, true)
		return deployment.Observation{Sequence: seq, At: at, Facts: true, AppChecks: &c}
	}
	valid := deployment.AppCheckResult{Status: "pass", ValidUntil: 200_000}
	stored := obs(1, 100, valid)
	writes, seq := 0, uint64(1)
	for at := uint64(110); at <= 400; at += 10 {
		seq++
		next := obs(seq, at, valid) // the checker is hung: same verdict, stale validity
		if observationNeedsWrite(&stored, next) {
			writes++
			stored = next
		}
	}
	if writes != 1 || stored.AppChecks.Status != "unknown" {
		t.Fatal("writes", writes, "status", stored.AppChecks.Status)
	}
}
