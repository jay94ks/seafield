// SPDX-License-Identifier: Apache-2.0

package enginedns

import (
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/engineops"
	"github.com/moby/moby/api/types/events"
)

func set(mode string, servers ...string) SetUpstreams {
	if servers == nil {
		servers = []string{}
	}
	return SetUpstreams{Request: engineops.Request{Op: "set-upstreams"}, Container: "c1", Mode: mode, Servers: servers}
}

func TestValidate(t *testing.T) {
	nine := make([]string, MaxServers+1)
	for i := range nine {
		nine[i] = "10.0.0.1"
	}
	for _, c := range []struct {
		name string
		q    SetUpstreams
		want []string // nil: refused
	}{
		{"default", set(Default), []string{}},
		{"none", set(None), []string{}},
		{"servers canonical", set(Servers, "10.0.0.1", "10.0.0.2:5353", "[fd00::1]:53", "::ffff:10.0.0.3"), []string{"10.0.0.1:53", "10.0.0.2:5353", "[fd00::1]:53", "10.0.0.3:53"}},
		{"eight servers", set(Servers, nine[:MaxServers]...), nil},
		{"nine servers", set(Servers, nine...), nil},
		{"servers empty", set(Servers), nil},
		{"default with servers", set(Default, "10.0.0.1"), nil},
		{"unknown mode", set("auto"), nil},
		{"hostname", set(Servers, "dns.example"), nil},
		{"port 0", set(Servers, "10.0.0.1:0"), nil},
		{"zone", set(Servers, "fe80::1%eth0"), nil},
		{"null servers", SetUpstreams{Request: engineops.Request{Op: "set-upstreams"}, Container: "c1", Mode: Default}, nil},
		{"no container", SetUpstreams{Request: engineops.Request{Op: "set-upstreams"}, Mode: None, Servers: []string{}}, nil},
		{"wrong op", SetUpstreams{Request: engineops.Request{Op: "set"}, Container: "c1", Mode: None, Servers: []string{}}, nil},
	} {
		got, err := c.q.Validate()
		if c.name == "eight servers" {
			if err != nil || len(got) != MaxServers {
				t.Errorf("%s: %v %v", c.name, got, err)
			}
			continue
		}
		if c.want == nil {
			if err == nil {
				t.Errorf("%s: accepted %v", c.name, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

func TestParse(t *testing.T) {
	ev := func(action string, a map[string]string) events.Message {
		return events.Message{Type: events.ContainerEventType, Action: events.Action(action), Actor: events.Actor{ID: "c1", Attributes: a}}
	}
	good := Result{Container: "c1", Upstream: "10.0.0.1:53", Result: Timeout, RTTms: 2000, Count: 3}
	if r, ok := Parse(ev(Action, good.Attributes())); !ok || r != good {
		t.Fatalf("round trip: %+v %v", r, ok)
	}
	bad := []events.Message{
		ev("start", good.Attributes()),
		{Type: events.NetworkEventType, Action: Action, Actor: events.Actor{ID: "c1", Attributes: good.Attributes()}},
		ev(Action, map[string]string{"upstream": "10.0.0.1:53", "result": "lost", "rtt_ms": "1", "count": "1"}),
		ev(Action, map[string]string{"upstream": "", "result": OK, "rtt_ms": "1", "count": "1"}),
		ev(Action, map[string]string{"upstream": "10.0.0.1:53", "result": OK, "rtt_ms": "-1", "count": "1"}),
		ev(Action, map[string]string{"upstream": "10.0.0.1:53", "result": OK, "rtt_ms": "1", "count": "0"}),
		ev(Action, map[string]string{"upstream": "10.0.0.1:53", "result": OK, "rtt_ms": "x", "count": "1"}),
	}
	for i, m := range bad {
		if r, ok := Parse(m); ok {
			t.Errorf("bad %d parsed: %+v", i, r)
		}
	}
}
