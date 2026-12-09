// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// A failing step logs when it starts, every stillFailingEvery while the
// cause stays, again when the cause changes, and once when it clears; the
// table holds only open entries, each step on its own.
func TestProblemsLogChangeRepeatAndRecovery(t *testing.T) {
	var out bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&out)
	log.SetFlags(0)
	defer func() { log.SetOutput(prev); log.SetFlags(flags) }()

	start := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	now := start
	p := problems{now: func() time.Time { return now }}
	at := func(d time.Duration) { now = start.Add(d) }

	p.observe(logsub.Engine, "modules", "managed", nil)
	p.observe(logsub.Engine, "modules", "managed", reconcile.ErrPending)
	at(time.Minute)
	p.observe(logsub.Engine, "modules", "managed", reconcile.ErrPending)
	p.observe(logsub.Engine, "modules", "certificates", errors.New("acme down"))
	at(stillFailingEvery)
	p.observe(logsub.Engine, "modules", "managed", reconcile.ErrPending)
	at(stillFailingEvery + time.Minute)
	p.observe(logsub.Engine, "modules", "managed", reconcile.ErrPending)
	if got := p.list(); len(got) != 2 || got[0].Step != "certificates" || got[1].Step != "managed" || got[1].Count != 4 || !got[1].First.Equal(start) || !got[1].Last.Equal(now) {
		t.Fatalf("open entries %+v", got)
	}
	at(2 * stillFailingEvery)
	p.observe(logsub.Engine, "modules", "managed", nil)
	p.observe(logsub.Engine, "modules", "managed", nil)
	if got := p.list(); len(got) != 1 || got[0].Step != "certificates" {
		t.Fatalf("cleared entry kept %+v", got)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 ||
		!strings.HasPrefix(lines[0], "WARN modules: managed failed, retrying: ") ||
		!strings.HasPrefix(lines[1], "WARN modules: certificates failed, retrying: acme down") ||
		!strings.HasPrefix(lines[2], "WARN modules: managed still failing since 2026-11-27T00:00:00Z (10m0s): ") ||
		lines[3] != "INFO modules: managed recovered after 20m0s sub=engine" {
		t.Fatalf("log lines:\n%s", out.String())
	}
}

// A different cause is a new entry: First moves and it is logged at once.
func TestProblemsNewCauseRestarts(t *testing.T) {
	var out bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&out)
	log.SetFlags(0)
	defer func() { log.SetOutput(prev); log.SetFlags(flags) }()

	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	p := problems{now: func() time.Time { return now }}
	p.observe(logsub.Members, "members", "join", errors.New("a"))
	now = now.Add(time.Minute)
	p.observe(logsub.Members, "members", "join", errors.New("b"))
	if got := p.list(); len(got) != 1 || got[0].Error != "b" || !got[0].First.Equal(now) || got[0].Count != 1 {
		t.Fatalf("%+v", got)
	}
	if n := strings.Count(out.String(), "failed, retrying"); n != 2 {
		t.Fatalf("log lines:\n%s", out.String())
	}
}

// Topic problems lists the open entries with the names topic waits uses.
func TestInspectProblems(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	r := &Runtime{}
	r.problems.now = func() time.Time { return now }
	r.problems.observe(logsub.Engine, "modules", "managed", errors.New(strings.Repeat("x", 3000)))
	got := r.inspectProblems("jay2", control.NodeInspectMaxBytes-1024)
	if got.Schema != 1 || got.Node != "jay2" || len(got.Problems) != 1 {
		t.Fatalf("%+v", got)
	}
	p := got.Problems[0]
	if p.Loop != "modules" || p.Step != "managed" || p.Count != 1 || p.First != uint64(now.UnixMilli()) || len(p.Error) != problemTextMax+3 {
		t.Fatalf("%+v", p)
	}
	r.problems.observe(logsub.Engine, "modules", "managed", nil)
	if got := r.inspectProblems("jay2", control.NodeInspectMaxBytes-1024); got.Problems != nil {
		t.Fatalf("%+v", got)
	}
}

// Many failing steps at once still fit topic problems: errors are cut first,
// then the entries that still do not fit are counted in Omitted.
func TestInspectProblemsFitsReply(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	r := &Runtime{}
	r.problems.now = func() time.Time { return now }
	long := errors.New(strings.Repeat("x", 3000))
	for i := range 60 { // 60 x 2KiB errors are over the 96KiB budget
		r.problems.observe(logsub.Engine, "modules", fmt.Sprintf("step-%02d", i), long)
	}
	max := control.NodeInspectMaxBytes - 1024
	got := r.inspectProblems("jay2", max)
	if raw, _ := json.Marshal(got); len(raw) > max {
		t.Fatalf("reply is %d bytes, over %d", len(raw), max)
	}
	if len(got.Problems) != 60 || got.Omitted != 0 || len(got.Problems[0].Error) != problemTextInspectFit+3 {
		t.Fatalf("cut errors should fit all 60: %d kept, %d omitted, error %d bytes", len(got.Problems), got.Omitted, len(got.Problems[0].Error))
	}

	for i := range 1000 {
		r.problems.observe(logsub.Engine, "members", fmt.Sprintf("step-%04d", i), long)
	}
	got = r.inspectProblems("jay2", max)
	if raw, _ := json.Marshal(got); len(raw) > max {
		t.Fatalf("reply is %d bytes, over %d", len(raw), max)
	}
	if got.Omitted == 0 || uint64(len(got.Problems))+got.Omitted != 1060 || got.Problems[0].Loop != "members" {
		t.Fatalf("%d kept, %d omitted, first %s", len(got.Problems), got.Omitted, got.Problems[0].Loop)
	}
}

// EN1: a drift-only run is skipped on a quiet engine only while the step's
// last run did not fail. A failing step's drift pass is its retry (sfc-web
// after rotate-key on the lab), so it runs, and the engine is not even asked.
func TestFailingStepDriftIsNeverSkipped(t *testing.T) {
	var p problems
	asked := 0
	quiet := func() bool { asked++; return true }
	if !skipDrift(true, p.failing("modules", "cluster-apps"), quiet) || asked != 1 {
		t.Fatal("a quiet drift-only run of a healthy step is skipped", asked)
	}
	p.observe(logsub.Engine, "modules", "cluster-apps", errors.New("sfc-web: key rotated"))
	if skipDrift(true, p.failing("modules", "cluster-apps"), quiet) || asked != 1 {
		t.Fatal("a failing step's drift pass was skipped", asked)
	}
	if !skipDrift(true, p.failing("modules", "registries"), quiet) {
		t.Fatal("another step's failure stopped a skip")
	}
	if skipDrift(false, false, quiet) {
		t.Fatal("a run with another reason was skipped")
	}
	p.observe(logsub.Engine, "modules", "cluster-apps", nil)
	if !skipDrift(true, p.failing("modules", "cluster-apps"), quiet) {
		t.Fatal("a recovered step stays unskippable")
	}
}
