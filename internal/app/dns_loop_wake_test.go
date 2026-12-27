// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/wait"
)

func TestDNSRoundSkipsOnlyARaftWake(t *testing.T) {
	hub := wait.NewHub()
	sub := hub.Watch("dns", wait.On(wait.Wake, wakeRaftObjects, wakeModulesKey), wait.On(wait.Leader), wait.On(wait.Contact))
	for _, c := range []struct {
		kind wait.Kind
		keys []string
		want bool
	}{
		{wait.Wake, []string{wakeRaftObjects}, true},
		{wait.Wake, []string{wakeModulesKey}, false},
		{wait.Leader, nil, false},
		{wait.Contact, []string{"server"}, false},
	} {
		hub.Notify(c.kind, c.keys...)
		why := sub.Reasons()
		if got := dnsRaftOnly(why); got != c.want {
			t.Errorf("%v: got %v, want %v", why, got, c.want)
		}
	}
	if dnsRaftOnly([]string{"wake:" + wakeModulesKey, "wake:" + wakeRaftObjects}) || dnsRaftOnly([]string{"drift"}) {
		t.Error("a run with another reason was taken for a Raft wake alone")
	}
}
