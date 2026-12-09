// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/moby/moby/api/types/events"
)

func TestEngineStoppedFollowsTheEngineMark(t *testing.T) {
	var r Runtime
	ev := func(action events.Action, id, by string) events.Message {
		attrs := map[string]string{}
		if by != "" {
			attrs[engineStoppedAttr] = by
		}
		return events.Message{Type: events.ContainerEventType, Action: action, Actor: events.Actor{ID: id, Attributes: attrs}}
	}
	r.noteEngineStopped(ev(events.ActionDie, "self", ""))
	r.noteEngineStopped(ev(events.ActionDie, "shut", "shutdown"))
	r.noteEngineStopped(ev(events.ActionDie, "crash", "restore"))
	r.noteEngineStopped(ev(events.ActionDie, "odd", "something"))
	for id, want := range map[string]bool{"self": false, "shut": true, "crash": true, "odd": false, "": false} {
		if r.stoppedByEngine(id) != want {
			t.Errorf("%q: want %v", id, want)
		}
	}
	// Started again (same container ID): its next exit is its own.
	r.noteEngineStopped(ev(events.ActionStart, "shut", ""))
	r.noteEngineStopped(ev(events.ActionDie, "shut", ""))
	if r.stoppedByEngine("shut") {
		t.Fatal("mark kept after the container started again")
	}
	r.noteEngineStopped(ev(events.ActionDestroy, "crash", ""))
	if r.stoppedByEngine("crash") {
		t.Fatal("mark kept after the container was removed")
	}
	for i := range maxEngineStopped + 10 {
		r.noteEngineStopped(ev(events.ActionDie, string(rune(0x100+i)), "restore"))
	}
	if len(r.engineStopped.Native) != maxEngineStopped {
		t.Fatal("log not capped", len(r.engineStopped.Native))
	}
}

// sfcd engine-stop stops through the engine API, so the die events carry no
// mark. Its list is merged when the engine is back, survives the replay of
// those die events, and its file is removed so the next engine-stop starts
// a new list.
func TestEngineStopListJoinsTheEngineMark(t *testing.T) {
	dir := t.TempDir()
	r := Runtime{waits: wait.NewHub(), engineStopListDir: dir}
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	r.noteEngineStopped(events.Message{Type: events.ContainerEventType, Action: events.ActionDie, Actor: events.Actor{ID: b, Attributes: map[string]string{engineStoppedAttr: "restore"}}})
	if err := engine.WriteStoppedList(dir, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	r.takeEngineStopList()
	if !r.stoppedByEngine(a) || !r.stoppedByEngine(b) || len(r.engineStopped.Native) != 2 {
		t.Fatal("engine-stop list not merged", r.engineStopped.Native)
	}
	if ids, err := engine.TakeStoppedList(dir); err != nil || ids != nil {
		t.Fatal("engine-stop list kept after merge", ids, err)
	}
	// The API stop's own die, read from the feed after the merge.
	r.noteEngineStopped(events.Message{Type: events.ContainerEventType, Action: events.ActionDie, Actor: events.Actor{ID: a, Attributes: map[string]string{"exitCode": "143"}}})
	if !r.stoppedByEngine(a) {
		t.Fatal("replayed die dropped the engine-stop mark")
	}
	r.noteEngineStopped(events.Message{Type: events.ContainerEventType, Action: events.ActionStart, Actor: events.Actor{ID: a}})
	if r.stoppedByEngine(a) {
		t.Fatal("mark kept after start")
	}
}
