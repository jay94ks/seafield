// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/observability"
)

// A script's name of any text leaves a report the cluster takes.
func TestExitCheckNameLeavesTheReportValid(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(row startTry) string {
		t.Helper()
		tries := startTryReport(map[string]startTry{"web": row})
		now := uint64(time.Now().UnixMilli())
		r := observability.Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "a", At: now, Index: 1,
			Host: &observability.Host{Version: "test", StartTries: tries}}
		copy(r.Key[:], key.Public().(ed25519.PublicKey))
		r.Signature = ed25519.Sign(key, observability.SigningBytes(r))
		if !r.Valid() {
			t.Fatal("the report is refused", len(tries.Rows[0].Why))
		}
		return tries.Rows[0].Why
	}
	row := startTry{Tenant: "t", App: "a", Task: "workload/task/t/a/web", Node: "a", Tries: 1}
	for _, name := range []string{strings.Repeat(`"`, 253), strings.Repeat("\U000E0001", 63)} {
		for _, asked := range [][3]string{{"", "", name}, {"", name, ""}, {name, "db", ""}} {
			_, _, denied := exitName("a", asked[0], asked[1], asked[2])
			if denied == nil {
				t.Fatal("taken as a cluster name", asked)
			}
			answer := exitStartOf(exitAnswer{Answer: exitWait, Interval: time.Minute, Seen: exitSeen{Denied: denied.Error()}}, false, time.Now().Unix())
			waiting := row
			applyStartAnswer(&waiting, answer, waiting.Task, time.Now().Unix())
			valid(waiting)
		}
	}
}

// A container a user started is no longer held stopped: its next abnormal end
// is a new one.
func TestUserStartEndsTheStop(t *testing.T) {
	seen := endedSeen(100, 1)
	seen.Ordinary = true
	row, _ := judgeStartTry(nil, seen, 101)
	applyStartAnswer(row, exitStartOf(exitAnswer{Answer: exitStop}, false, 101), "task", 101)
	running := seen
	running.Exited, running.Started = false, seen.Started+int64(10*time.Second)
	row, v := judgeStartTry(row, running, 115)
	if row != nil || v.Start {
		t.Fatal("still held", row, v)
	}
	ended := running
	ended.Exited, ended.ExitedAt = true, running.Started+int64(time.Minute)
	row, v = judgeStartTry(row, ended, 175)
	if row == nil || row.Kept || !v.Start {
		t.Fatal("not asked again", row, v)
	}
}

// A long wait of the exit check gives no tries back.
func TestExitWaitKeepsTheCountOfTries(t *testing.T) {
	at := startTimes{every: 300, window: 900}
	sec := int64(time.Second)
	seen := endedSeen(1000, 1)
	seen.Ordinary = true
	var row *startTry
	now, starts, waited, handed := int64(1001), 0, false, false
	for step := 0; step < 100 && !handed; step++ {
		next, v := judgeStartTry(row, seen, now, at)
		if next == nil {
			t.Fatal("the count was dropped after", starts)
		}
		row, handed = next, v.HandOver
		if !v.Start {
			now = max(now+1, v.WakeAt)
			continue
		}
		if starts == 1 && !waited {
			applyStartAnswer(row, startAnswer{Kind: startWait}, "task", now)
			now, waited = now+1200, true
		}
		start, wake, _, _ := applyStartAnswer(row, startAnswer{Kind: startReady}, "task", now)
		if !start {
			now = wake
			continue
		}
		starts++
		// It runs for a second and ends again.
		seen.Started, seen.ExitedAt = now*sec, (now+1)*sec
		now += 2
	}
	if starts != 3 || !waited || !handed {
		t.Fatal(starts, waited, handed, row)
	}
}

// The service that did not answer is a field of its own.
func TestExitWaitNamesTheService(t *testing.T) {
	a := exitAnswer{Answer: exitWait, Interval: time.Minute}
	a.Seen.LastFailed = exitService{"data", "postgres"}
	row := startTry{Tenant: "t", App: "a", Task: "workload/task/t/a/web", Node: "a"}
	applyStartAnswer(&row, exitStartOf(a, false, 100), row.Task, 100)
	got := startTryReport(map[string]startTry{"web": row}).Rows[0]
	if got.Unanswered != "data/postgres" || len(got.Waits) != 0 {
		t.Fatal(got)
	}
}
