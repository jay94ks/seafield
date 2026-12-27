// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/observability"
)

// triesSim drives judgeStartTry over one container, times in seconds.
type triesSim struct {
	t                *testing.T
	row              *startTry
	c                startSeen
	starts, handOver int
}

func newTriesSim(t *testing.T) *triesSim {
	// Running since 100, then the engine stopped it.
	return &triesSim{t: t, c: startSeen{Native: "n", Task: "web", Started: 100e9, ExitedAt: 900e9, Exited: true, ExitCode: 137, Stopped: true}}
}

func (s *triesSim) at(now int64) startVerdict {
	row, v := judgeStartTry(s.row, s.c, now)
	s.row = row
	if v.Start {
		s.starts++
	}
	if v.HandOver {
		s.handOver++
	}
	return v
}

// started: the asked start started the container at at.
func (s *triesSim) started(at int64) {
	s.c.Started, s.c.Exited, s.c.Stopped = at*1e9, false, false
}

func (s *triesSim) died(at int64, code int) {
	s.c.Exited, s.c.ExitedAt, s.c.ExitCode = true, at*1e9, code
}

func (s *triesSim) want(starts, handOver int) {
	s.t.Helper()
	if s.starts != starts || s.handOver != handOver {
		s.t.Fatalf("starts %d hand-overs %d, want %d %d (%+v)", s.starts, s.handOver, starts, handOver, s.row)
	}
}

const t0 = int64(1000)

func firstTry(t *testing.T) *triesSim {
	s := newTriesSim(t)
	s.at(990)
	s.want(1, 0)
	s.started(t0)
	s.at(t0 + 1)
	return s
}

func TestStartTriesDiesEveryTime(t *testing.T) {
	s := firstTry(t)
	s.died(t0+2, 1)
	if v := s.at(t0 + 3); v.WakeAt != t0+300 {
		t.Fatal("wake", v.WakeAt)
	}
	s.want(1, 0)
	s.at(t0 + 300)
	s.want(2, 0)
	s.started(t0 + 301)
	s.died(t0+302, 1)
	s.at(t0 + 303)
	s.want(2, 0)
	s.at(t0 + 600)
	s.want(3, 0)
	s.started(t0 + 601)
	s.died(t0+602, 1)
	s.at(t0 + 603)
	s.want(3, 1)
	if s.row.Tries != 3 {
		t.Fatal("tries", s.row.Tries)
	}
	s.at(t0 + 2000)
	s.want(3, 1)
}

func TestStartTriesComesUpAtTheSecond(t *testing.T) {
	s := firstTry(t)
	s.died(t0+2, 1)
	s.at(t0 + 300)
	s.started(t0 + 301)
	if v := s.at(t0 + 302); v.WakeAt != t0+900 {
		t.Fatal("wake", v.WakeAt)
	}
	s.at(t0 + 900)
	if s.row != nil {
		t.Fatal("kept", s.row)
	}
	s.want(2, 0)
}

func TestStartTriesEndsWithZero(t *testing.T) {
	s := firstTry(t)
	s.died(t0+2, 0)
	s.at(t0 + 3)
	s.at(t0 + 300)
	if s.row != nil {
		t.Fatal("kept", s.row)
	}
	s.want(1, 0)
}

// A container that ended on its own before the reboot has no record.
func TestStartTriesLeavesOneThatEndedOnItsOwn(t *testing.T) {
	s := newTriesSim(t)
	s.c.Stopped = false
	s.at(990)
	s.want(0, 0)
	if s.row != nil {
		t.Fatal("kept", s.row)
	}
}

// A moment at which it ran is not made up later.
func TestStartTriesSkipsAMomentItRan(t *testing.T) {
	s := firstTry(t)
	s.at(t0 + 300)
	s.want(1, 0)
	s.died(t0+400, 1)
	s.at(t0 + 401)
	s.want(1, 0)
	s.at(t0 + 600)
	s.want(2, 0)
}

// sfcd down over both moments: one try, not two.
func TestStartTriesOverdueOnce(t *testing.T) {
	s := firstTry(t)
	s.died(t0+2, 1)
	s.at(t0 + 700)
	s.want(2, 0)
	s.at(t0 + 701) // asked again while not seen started
	s.started(t0 + 702)
	s.died(t0+703, 1)
	s.starts = 0
	s.at(t0 + 704)
	s.want(0, 1)
}

// A start that could not be made is asked again and is not counted.
func TestStartTriesNotMadeIsNoTry(t *testing.T) {
	s := newTriesSim(t)
	s.at(990)
	s.c.Stopped = false // the mark is gone, the start is still not seen
	s.at(991)
	s.want(2, 0)
	if s.row.Tries != 0 || s.row.T0 != 0 {
		t.Fatal("counted", s.row)
	}
}

// A second engine stop while it runs starts the count afresh; one found
// already exited at a reboot keeps it.
func TestStartTriesSecondReboot(t *testing.T) {
	s := firstTry(t)
	s.died(t0+2, 1)
	s.at(t0 + 3) // a reboot does not mark an exited container
	if s.row == nil || s.row.Tries != 1 {
		t.Fatal("lost", s.row)
	}
	s.at(t0 + 300)
	s.started(t0 + 301)
	s.at(t0 + 302)
	s.died(t0+350, 137)
	s.c.Stopped = true
	s.at(t0 + 400)
	s.want(3, 0)
	s.started(t0 + 401)
	s.at(t0 + 402)
	if s.row.Tries != 1 || s.row.T0 != t0+401 {
		t.Fatal("not afresh", s.row)
	}
}

func TestStartTriesForgottenWhenSomeoneElseActs(t *testing.T) {
	for name, act := range map[string]func(*triesSim){
		"restart":  func(s *triesSim) { s.c.Started = (t0 + 50) * 1e9 },
		"stop":     func(s *triesSim) { s.c.Controlled = true },
		"redeploy": func(s *triesSim) { s.c.Registration = [32]byte{1} },
	} {
		t.Run(name, func(t *testing.T) {
			s := firstTry(t)
			s.died(t0+2, 1)
			s.at(t0 + 3)
			act(s)
			s.at(t0 + 300)
			if s.row != nil {
				t.Fatal("kept", s.row)
			}
			s.want(1, 0)
		})
	}
}

func TestStartTryReportOrder(t *testing.T) {
	rows := map[string]startTry{}
	for i := range 20 {
		n := string(rune('a' + i))
		rows[n] = startTry{Task: n, Tries: 1, Slot: 1, T0: int64(2000 - i)}
	}
	rows["z"] = startTry{Task: "z", Tries: 3, Slot: 3, HandedOver: 5}
	rows["unstarted"] = startTry{Task: "u", Slot: 1}
	got := startTryReport(rows)
	if got.Total != 21 || len(got.Rows) != observability.MaxStartTries || !got.Rows[0].HandedOver || got.Rows[1].Task != "t" || got.Rows[1].Next != uint64(1981+int64(startTryInterval/time.Second)) {
		t.Fatalf("%d %+v", got.Total, got.Rows[:2])
	}
}

// The running report can arrive while the mark is still on the container.
func TestStartTriesStartSeenBeforeItsMarkIsCleared(t *testing.T) {
	s := newTriesSim(t)
	s.at(990)
	s.started(t0)
	s.c.Stopped = true
	s.at(t0 + 1)
	if s.row == nil || s.row.Tries != 1 || s.row.T0 != t0 {
		t.Fatal("not counted", s.row)
	}
}
