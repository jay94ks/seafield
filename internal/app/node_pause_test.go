// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/membership"
)

func TestJudgePause(t *testing.T) {
	on := membership.Pause{Enabled: true, Revision: 3, At: 100}
	held := on
	held.Hold = true
	off := membership.Pause{Revision: 4, At: 100}
	rows := []pauseRow{{Native: "a", State: pauseStopped}, {Native: "b"}}
	stopped := []pauseRow{{Native: "a", State: pauseStopped}, {Native: "b", State: pauseLeft}}
	idle := int64(1800)
	for name, c := range map[string]struct {
		mark membership.Pause
		rec  *pauseRecord
		boot string
		now  int64
		want pauseStep
	}{
		"never paused":             {membership.Pause{}, nil, "x", 100, pauseIdle},
		"first pass":               {on, nil, "x", 100, pauseBegin},
		"a row left":               {on, &pauseRecord{Revision: 3, Boot: "x", Rows: rows}, "x", 100, pauseStop},
		"all stopped":              {on, &pauseRecord{Revision: 3, Boot: "x", Rows: stopped}, "x", 100, pauseFinish},
		"waits":                    {on, &pauseRecord{Revision: 3, Boot: "x", Done: 200, Rows: stopped}, "x", 200 + idle - 1, pauseIdle},
		"no boot for 30 min":       {on, &pauseRecord{Revision: 3, Boot: "x", Done: 200, Rows: stopped}, "x", 200 + idle, pauseLift},
		"held":                     {held, &pauseRecord{Revision: 3, Boot: "x", Done: 200, Rows: stopped}, "x", 200 + 10*idle, pauseIdle},
		"new boot, mark still set": {on, &pauseRecord{Revision: 3, Boot: "x", Done: 200, Rows: stopped}, "y", 201, pauseLift},
		"new boot in the middle":   {held, &pauseRecord{Revision: 3, Boot: "x", Rows: rows}, "y", 201, pauseLift},
		"resume in the middle":     {off, &pauseRecord{Revision: 3, Boot: "x", Rows: rows}, "x", 201, pauseLift},
		"lifted, mark still set":   {on, &pauseRecord{Revision: 3, Boot: "x", Lifted: true}, "y", 201, pauseLift},
		"lifted and off":           {off, &pauseRecord{Revision: 3, Boot: "x", Lifted: true}, "y", 201, pauseIdle},
		"paused again":             {membership.Pause{Enabled: true, Revision: 5, At: 300}, &pauseRecord{Revision: 3, Boot: "x", Lifted: true}, "x", 300, pauseBegin},
	} {
		if got, _ := judgePause(c.mark, c.rec, c.boot, c.now); got != c.want {
			t.Errorf("%s: step %d, want %d", name, got, c.want)
		}
	}
}

func TestPauseStopsContainersWithAVolumeLast(t *testing.T) {
	rows := []pauseRow{{Native: "db", Volume: true}, {Native: "web"}, {Native: "gone", State: pauseStopped}}
	if i := nextPauseRow(rows); rows[i].Native != "web" {
		t.Fatal("first", rows[i])
	}
	rows[1].State = pauseStopped
	if i := nextPauseRow(rows); rows[i].Native != "db" {
		t.Fatal("last", rows[i])
	}
}

// A stop cut short keeps its mark; the next boot or resume starts it.
func TestPauseStopOutcome(t *testing.T) {
	lost := errors.New("reply lost")
	up := func() (bool, error) { return true, nil }
	down := func() (bool, error) { return false, nil }
	unknown := func() (bool, error) { return false, lost }
	for name, c := range map[string]struct {
		interrupted bool
		stop        error
		running     func() (bool, error)
		want        uint8
	}{
		"stopped":                   {false, nil, up, pauseStopped},
		"sfcd ends in the grace":    {true, context.Canceled, up, pauseStopping},
		"reply lost, it stopped":    {false, lost, down, pauseStopped},
		"reply lost, state unknown": {false, lost, unknown, pauseStopped},
		"refused and running":       {false, lost, up, pauseLeft},
	} {
		if got, _ := pauseStopOutcome(c.interrupted, c.stop, c.running); got != c.want {
			t.Errorf("%s: state %d, want %d", name, got, c.want)
		}
	}
}

// Resume and pause again before the server saw the resume: what the first
// pause stopped is still started later.
func TestPauseCarriesWhatAnUnliftedPauseStopped(t *testing.T) {
	old := []pauseRow{{Native: "a", State: pauseStopped}, {Native: "b", State: pauseStopping}, {Native: "c"}, {Native: "d", State: pauseLeft}}
	got := carryPaused(old, []pauseRow{{Native: "b"}, {Native: "e"}})
	var natives []string
	for _, row := range got {
		natives = append(natives, row.Native)
	}
	if !slices.Equal(natives, []string{"b", "e", "a"}) || got[2].State != pauseStopped {
		t.Fatal(got)
	}
}

// Within each group the container nothing left depends on stops first.
func TestPauseStopsDependentsFirst(t *testing.T) {
	rows := []pauseRow{{Native: "db", Volume: true}, {Native: "api", Rank: 1}, {Native: "web"}, {Native: "cache", Volume: true, Rank: 2}}
	var order []string
	for i := nextPauseRow(rows); i >= 0; i = nextPauseRow(rows) {
		order = append(order, rows[i].Native)
		rows[i].State = pauseStopped
	}
	if want := []string{"web", "api", "db", "cache"}; !slices.Equal(order, want) {
		t.Fatal(order)
	}
}
