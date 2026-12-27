// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"
)

func endedSeen(started int64, code int) startSeen {
	return startSeen{Native: "c1", Tenant: "shop", App: "web", Task: "workload/task/shop/web/api", Node: "n1", Started: started * int64(time.Second), ExitedAt: (started + 1) * int64(time.Second), Exited: true, ExitCode: code, Ordinary: true}
}

// An abnormal end waits without using a try, starts once what it waited for
// is there, and the three tries count from that start.
func TestWaitIsNoTry(t *testing.T) {
	waiting := startAnswer{Kind: startWait, Waits: []string{"data/postgres"}}
	row, v := judgeStartTry(nil, endedSeen(100, 1), 200)
	if !v.Start {
		t.Fatal("an abnormal end of a service with wait_for is not tried")
	}
	for _, now := range []int64{200, 2000, 9000} {
		start, wake, began, ended := applyStartAnswer(row, waiting, "task", now)
		if start || wake != now+startWaitLook || began != (now == 200) || ended {
			t.Fatal(now, start, wake, began, ended)
		}
		if row, v = judgeStartTry(row, endedSeen(100, 1), now+startWaitLook); !v.Start || row.Tries != 0 || row.T0 != 0 || row.WaitingSince != 200 {
			t.Fatal("waiting changed the count", now, row, v)
		}
	}
	start, at, _, ended := applyStartAnswer(row, startAnswer{}, "task", 9100)
	if !start {
		if at < 9100 || at > 9100+startSpread {
			t.Fatal("spread", at)
		}
		start, _, _, ended = applyStartAnswer(row, startAnswer{}, "task", at)
	}
	if !start || !ended || row.WaitingSince != 0 || row.Waits != "" {
		t.Fatal(start, ended, row)
	}
	row, _ = judgeStartTry(row, startSeen{Native: "c1", Started: 9105 * int64(time.Second), Ordinary: true}, 9106)
	if row == nil || row.T0 != 9105 || row.Tries != 1 {
		t.Fatal("T0 is the first start that was made", row)
	}
}

func TestOrdinaryEndsThatAreNotTried(t *testing.T) {
	for name, seen := range map[string]startSeen{
		"code 0":            endedSeen(100, 0),
		"a user stopped it": func() startSeen { s := endedSeen(100, 1); s.Controlled = true; return s }(),
		"without wait_for":  func() startSeen { s := endedSeen(100, 1); s.Ordinary = false; return s }(),
	} {
		if row, v := judgeStartTry(nil, seen, 200); row != nil || v.Start {
			t.Error(name, row, v)
		}
	}
	// Someone else starts it while it waits: the wait is dropped.
	row, _ := judgeStartTry(nil, endedSeen(100, 1), 200)
	applyStartAnswer(row, startAnswer{Kind: startWait, Waits: []string{"data/postgres"}}, "task", 200)
	if next, v := judgeStartTry(row, startSeen{Native: "c1", Started: 300 * int64(time.Second), Ordinary: true}, 301); next != nil || v.Start {
		t.Fatal(next, v)
	}
}

func TestSecondEndForMemoryIsHandedOver(t *testing.T) {
	oom := func(started int64) startSeen { s := endedSeen(started, 137); s.OOM = true; return s }
	row, _ := judgeStartTry(nil, oom(100), 200)
	row, _ = judgeStartTry(row, startSeen{Native: "c1", Started: 200 * int64(time.Second), Ordinary: true}, 201)
	next, v := judgeStartTry(row, oom(200), 200+int64(startTryInterval/time.Second))
	if v.Start || !v.HandOver || next.HandedOver == 0 {
		t.Fatal(next, v)
	}
}

func TestOnlyTheSmallestKeyOfARingStarts(t *testing.T) {
	wait := func(task, service string, waits ...string) waitingStart { return waitingStart{task, service, waits} }
	a, b := wait("t/a", "one/a", "two/b"), wait("t/b", "two/b", "one/a")
	waiting := map[string][]waitingStart{"one/a": {a}, "two/b": {b}}
	if !cycleStarts(a, waiting) || cycleStarts(b, waiting) {
		t.Fatal("two apps that wait for each other")
	}
	// A chain that ends at a service that is down is no ring.
	if cycleStarts(a, map[string][]waitingStart{"two/b": {wait("t/b", "two/b", "data/db")}}) {
		t.Fatal("started while its database is down")
	}
	// Waiting for a ring is not being in it.
	before := wait("t/0", "one/front", "one/a")
	waiting["one/front"] = []waitingStart{before}
	if cycleStarts(before, waiting) {
		t.Fatal("started although only what it waits for is in a ring")
	}
	// Beside the ring something is missing: nobody starts.
	half := wait("t/a", "one/a", "two/b", "data/db")
	if cycleStarts(half, map[string][]waitingStart{"one/a": {half}, "two/b": {b}}) {
		t.Fatal("started while one of its targets is down")
	}
}

// Without wait_for an end with a code other than 0 is not tried, whatever
// else is kept.
func TestWithoutWaitForAnAbnormalEndIsNotTried(t *testing.T) {
	for name, code := range map[string]int{"code 1": 1, "killed for memory": 137, "stopped": 143} {
		seen := endedSeen(100, code)
		seen.Ordinary = false
		if row, v := judgeStartTry(nil, seen, 200); row != nil || v.Start || v.HandOver {
			t.Error(name, row, v)
		}
	}
}

// A long wait at the second try does not use up the window: the tries count
// from the start that is made when the wait ends.
func TestTheCountStartsAgainAfterAWait(t *testing.T) {
	every := int64(startTryInterval / time.Second)
	row, _ := judgeStartTry(nil, endedSeen(100, 1), 200)
	row, _ = judgeStartTry(row, startSeen{Native: "c1", Started: 200 * int64(time.Second), Ordinary: true}, 201)
	now := 200 + every
	row, v := judgeStartTry(row, endedSeen(200, 1), now)
	if !v.Start || row.Tries != 1 {
		t.Fatal(row, v)
	}
	applyStartAnswer(row, startAnswer{Kind: startWait, Waits: []string{"data/postgres"}}, "task", now)
	now += 4 * every
	start, at, _, _ := applyStartAnswer(row, startAnswer{}, "task", now)
	if !start {
		now = at
		start, _, _, _ = applyStartAnswer(row, startAnswer{}, "task", now)
	}
	if !start || row.T0 != 0 || row.Tries != 0 {
		t.Fatal(start, row)
	}
	// Three tries from here, then the hand-over.
	for try := range 3 {
		started := now
		row, _ = judgeStartTry(row, startSeen{Native: "c1", Started: started * int64(time.Second), Ordinary: true}, started+1)
		if row == nil || int(row.Tries) != try+1 {
			t.Fatal(try, row)
		}
		if try == 2 {
			break
		}
		now = row.T0 + int64(row.Slot)*every
		var again startVerdict
		row, again = judgeStartTry(row, endedSeen(started, 1), now)
		if !again.Start {
			t.Fatal(try, row, again)
		}
	}
	row, v = judgeStartTry(row, endedSeen(now, 1), now+2)
	if !v.HandOver || v.Start {
		t.Fatal(row, v)
	}
}
