// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"
)

// A restart makes the owner's renewals fail and the leader ignore them: each
// side says it once per change of reason, and once more when it recovers,
// never once per retry.
func TestRenewalWaitPointsAreSaidOnEntryAndExitOnly(t *testing.T) {
	var out bytes.Buffer
	previous := logsub.Default()
	logsub.SetDefault(logsub.New(&out, 1<<16))
	defer logsub.SetDefault(previous)
	ownerRenewalSaid, leaderRenewalSaid = changeLog{}, changeLog{}
	const stage = "tenant/app/workload/task/tenant/app/web"
	lines := func(part string) int { return strings.Count(out.String(), part) }

	for i := 0; i < 5; i++ {
		sayOwnerRenewalFailed(stage, errors.New("SFCP peer not connected"))
	}
	if lines("renewal of "+stage+" to the leader failed: SFCP peer not connected") != 1 {
		t.Fatal("a repeating owner failure is one line:", out.String())
	}
	sayOwnerRenewalFailed(stage, errors.New("context deadline exceeded"))
	if lines("failed:") != 2 {
		t.Fatal("a new reason is a new line")
	}
	sayOwnerRenewalWorks(stage)
	sayOwnerRenewalWorks(stage)
	if lines("works again") != 1 {
		t.Fatal("the exit is said once")
	}

	for i := 0; i < 4; i++ {
		sayLeaderRenewalIgnored(stage, "the report's operation is not the active one")
	}
	if lines("ignored by the leader: the report's operation") != 1 {
		t.Fatal("a repeating leader refusal is one line")
	}
	sayLeaderRenewalTaken(stage)
	sayLeaderRenewalTaken(stage)
	if lines("accepted by the leader again") != 1 {
		t.Fatal("the leader's exit is said once")
	}
	// A key that never failed says nothing when it works.
	sayOwnerRenewalWorks("other")
	sayLeaderRenewalTaken("other")
	if lines("other") != 0 {
		t.Fatal("a healthy renewal logged a line")
	}
}

func TestObservationWriteReasonNamesTheCondition(t *testing.T) {
	next := deployment.Observation{}
	if observationWriteReason(nil, next) != "no fact is stored" {
		t.Fatal("no stored fact")
	}
	if observationWriteReason(&deployment.Observation{Expired: true}, next) != "the stored fact expired" {
		t.Fatal("expired fact")
	}
	if observationWriteReason(&deployment.Observation{}, next) != "the fact differs from the stored one" {
		t.Fatal("changed fact")
	}
}

func TestObservationWriteReasonNamesDifferingFields(t *testing.T) {
	old := deployment.Observation{Sequence: 1, At: 10, Healthy: true, Key: "web"}
	next := old
	next.Sequence, next.At, next.Healthy, next.Native = 2, 20, false, "c1"
	got := observationWriteReason(&old, next)
	want := "the fact differs from the stored one: Healthy true -> false; Native \"\" -> \"c1\""
	if got != want {
		t.Fatalf("reason = %q, want %q", got, want)
	}
	same := old
	same.Sequence, same.At = 2, 20
	if observationDiff(old, same) != "" {
		t.Fatal("a renewal named a field")
	}
}
