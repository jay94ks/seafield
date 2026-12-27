// SPDX-License-Identifier: Apache-2.0

package app

import (
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/moby/moby/api/types/events"
)

func TestIdentityEventKey(t *testing.T) {
	owned := func(o string) bool { return o == "n" }
	ct := func(action events.Action, owner, key string) events.Message {
		return events.Message{Type: events.ContainerEventType, Action: action, Actor: events.Actor{Attributes: map[string]string{"org.sfc.owner": owner, "org.sfc.key": key}}}
	}
	for name, c := range map[string]struct {
		m    events.Message
		want string
	}{
		"start":              {ct(events.ActionStart, "n", "task"), "task"},
		"die":                {ct(events.ActionDie, "n", "task"), "task"},
		"oom":                {ct(events.ActionOOM, "n", "task"), "task"},
		"destroy":            {ct(events.ActionDestroy, "n", "task"), "task"},
		"no key":             {ct(events.ActionStart, "n", ""), identityAllKey},
		"foreign owner":      {ct(events.ActionStart, "x", "task"), ""},
		"exec":               {ct(events.ActionExecStart, "n", "task"), ""},
		"network connect":    {events.Message{Type: events.NetworkEventType, Action: events.ActionConnect}, identityAllKey},
		"network disconnect": {events.Message{Type: events.NetworkEventType, Action: events.ActionDisconnect}, identityAllKey},
		"image":              {events.Message{Type: events.ImageEventType, Action: events.ActionPull}, ""},
	} {
		if got := identityEventKey(c.m, owned); got != c.want {
			t.Errorf("%s: key %q, want %q", name, got, c.want)
		}
	}
	if identityEventKey(ct(events.ActionStart, "", "task"), owned) != "" {
		t.Error("an event was matched with no owner")
	}
	// An earlier identity of this node still owns containers.
	both := func(o string) bool { return o == "n" || o == "old" }
	if got := identityEventKey(ct(events.ActionDie, "old", "task"), both); got != "task" {
		t.Errorf("an earlier owner's container event was dropped: %q", got)
	}
}

func TestIdentityEventsReachTheOwnersManager(t *testing.T) {
	cur := &Runtime{owner: "n"}
	old := &Runtime{owner: "old", parentRuntime: cur}
	cur.nativeOwners = []*Runtime{old}
	for _, rt := range []*Runtime{cur, old} {
		var err error
		rt.workload, err = workload.OpenManager(filepath.Join(t.TempDir(), "w.db"), &engine.Client{Owner: rt.owner}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rt.workload.Close() })
		cur.identityOpened(rt.workload)
	}
	if !cur.identityOwned("old") || cur.identityOwned("other") {
		t.Fatal("owner labels are not told apart")
	}
	// The feed connects after the earlier owner opened and before a later one.
	cur.identityFeed(true)
	late := &Runtime{owner: "later", parentRuntime: cur}
	late.workload, _ = workload.OpenManager(filepath.Join(t.TempDir(), "w.db"), &engine.Client{Owner: "later"}, nil)
	t.Cleanup(func() { _ = late.workload.Close() })
	cur.identityOpened(late.workload)
	if !late.workload.IdentityEventsLive() || !old.workload.IdentityEventsLive() {
		t.Fatal("a manager opened after the feed connected stayed off")
	}
	cur.identityFeed(false)
	if cur.workload.IdentityEventsLive() || old.workload.IdentityEventsLive() {
		t.Fatal("the feed's loss did not switch the cache off")
	}
}
