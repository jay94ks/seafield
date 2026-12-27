// SPDX-License-Identifier: Apache-2.0

package ingress

import "testing"

func TestBackendLoad(t *testing.T) {
	i := &instance{flows: map[uint64]activeFlow{
		1: {at: pinnedTo{"api", "a", 3}},
		2: {at: pinnedTo{"api", "a", 3}, realtime: true},
		3: {at: pinnedTo{"api", "b", 3}},
		4: {at: pinnedTo{"api", "a", 2}},
	}}
	i.record.Spec.Services = []Service{{ID: "api", Backends: []BackendSpec{
		{ID: "a", Task: "t", Generation: 3},
		{ID: "b", Task: "u", Generation: 3},
	}}}
	ask := BackendAsk{Key: "k", Service: "api", Task: "t", Generation: 3}
	own := func(task string) bool { return false }
	got := i.backendLoad(ask, own)
	if got.Applied || got.Requests != 1 || got.Realtime != 1 {
		t.Fatalf("%+v", got)
	}
	i.record.Spec.Services[0].Backends[0].Suspended = true
	if got = i.backendLoad(ask, own); !got.Applied || got.Requests != 1 {
		t.Fatalf("%+v", got)
	}
	ask.Task = "gone"
	if got = i.backendLoad(ask, own); !got.Applied || got.Requests != 0 {
		t.Fatalf("%+v", got)
	}

	// A gateway that serves through a backend grant keeps the instance
	// under its own key.
	ask.Task = "t"
	m := &Manager{instances: map[string]*instance{LocalInstancePrefix + "k#1.0": i}}
	if got = m.BackendLoad([]BackendAsk{ask}, own)[0]; !got.Carried || got.Requests != 1 {
		t.Fatalf("%+v", got)
	}
	if got = (&Manager{}).BackendLoad([]BackendAsk{ask}, own)[0]; got.Carried || !got.Applied || got.Another {
		t.Fatalf("%+v", got)
	}
}

// Only a healthy backend of another server counts as a copy.
func TestBackendLoadAnother(t *testing.T) {
	i := &instance{}
	i.record.Spec.Services = []Service{{ID: "api", Backends: []BackendSpec{
		{ID: "a", Task: "t", Generation: 3},
		{ID: "b", Task: "u", Generation: 3},
	}}}
	health := func(healthy bool) {
		j := BalanceJournal{Backends: []BackendRecord{{Spec: Backend{ID: "b", Generation: 3}}}}
		j.Backends[0].Spec.Healthy = healthy
		i.record.Balances = map[string]BalanceJournal{"api": j}
	}
	ask := BackendAsk{Key: "k", Service: "api", Task: "t", Generation: 3}
	mine := func(task string) bool { return task == "t" }
	health(false)
	if i.backendLoad(ask, mine).Another {
		t.Fatal("a dead copy counted")
	}
	health(true)
	if !i.backendLoad(ask, mine).Another {
		t.Fatal("the healthy copy did not count")
	}
	if i.backendLoad(ask, func(string) bool { return true }).Another {
		t.Fatal("the asking server's own backend counted")
	}
}
