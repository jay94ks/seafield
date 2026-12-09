// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The same report from the same read keeps its request ID (an uncertain
// resend), and from a later read asks again: a refused dispatch is not
// answered from its stored receipt forever (lab iwtest1 2026-12-05).
func TestMemberReportRequestIDMovesWithTheRead(t *testing.T) {
	r := control.MemberReport{Schema: 1, Action: "dispatch", Node: "41c56ea0cabf27cd", Expected: 37, JobID: 1, ConfigurationIndex: 101, RootRevision: 349, Epoch: 1}
	a := memberReportRequestID(r, 500)
	if b := memberReportRequestID(r, 500); a != b {
		t.Fatalf("same read: %s, %s", a, b)
	}
	signed := r
	signed.RequestID, signed.Signature = a, []byte("sig")
	if b := memberReportRequestID(signed, 500); a != b {
		t.Fatal("the ID depends on the ID or signature it replaces")
	}
	if b := memberReportRequestID(r, 501); a == b {
		t.Fatal("a later read reuses the ID")
	}
	other := r
	other.Expected = 38
	if b := memberReportRequestID(other, 500); a == b {
		t.Fatal("a different report reuses the ID")
	}
}
