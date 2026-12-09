// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"reflect"
	"testing"

	"github.com/moby/moby/api/types/events"
)

func dnsSet(mode string, servers ...string) DNSSetUpstreams {
	if servers == nil {
		servers = []string{}
	}
	return DNSSetUpstreams{Request: Request{Op: "set-upstreams"}, Container: "c1", Mode: mode, Servers: servers}
}

func TestDNSValidate(t *testing.T) {
	nine := make([]string, DNSMaxServers+1)
	for i := range nine {
		nine[i] = "10.0.0.1"
	}
	for _, c := range []struct {
		name string
		q    DNSSetUpstreams
		want []string // nil: refused
	}{
		{"default", dnsSet(DNSDefault), []string{}},
		{"none", dnsSet(DNSNone), []string{}},
		{"servers canonical", dnsSet(DNSServers, "10.0.0.1", "10.0.0.2:5353", "[fd00::1]:53", "::ffff:10.0.0.3"), []string{"10.0.0.1:53", "10.0.0.2:5353", "[fd00::1]:53", "10.0.0.3:53"}},
		{"eight servers", dnsSet(DNSServers, nine[:DNSMaxServers]...), nil},
		{"nine servers", dnsSet(DNSServers, nine...), nil},
		{"servers empty", dnsSet(DNSServers), nil},
		{"default with servers", dnsSet(DNSDefault, "10.0.0.1"), nil},
		{"unknown mode", dnsSet("auto"), nil},
		{"hostname", dnsSet(DNSServers, "dns.example"), nil},
		{"port 0", dnsSet(DNSServers, "10.0.0.1:0"), nil},
		{"zone", dnsSet(DNSServers, "fe80::1%eth0"), nil},
		{"null servers", DNSSetUpstreams{Request: Request{Op: "set-upstreams"}, Container: "c1", Mode: DNSDefault}, nil},
		{"no container", DNSSetUpstreams{Request: Request{Op: "set-upstreams"}, Mode: DNSNone, Servers: []string{}}, nil},
		{"wrong op", DNSSetUpstreams{Request: Request{Op: "set"}, Container: "c1", Mode: DNSNone, Servers: []string{}}, nil},
	} {
		got, err := c.q.Validate()
		if c.name == "eight servers" {
			if err != nil || len(got) != DNSMaxServers {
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

func TestDNSParse(t *testing.T) {
	ev := func(action string, a map[string]string) events.Message {
		return events.Message{Type: events.ContainerEventType, Action: events.Action(action), Actor: events.Actor{ID: "c1", Attributes: a}}
	}
	good := DNSResult{Container: "c1", Upstream: "10.0.0.1:53", Result: DNSTimeout, RTTms: 2000, Count: 3}
	if r, ok := DNSParse(ev(DNSAction, good.Attributes())); !ok || r != good {
		t.Fatalf("round trip: %+v %v", r, ok)
	}
	bad := []events.Message{
		ev("start", good.Attributes()),
		{Type: events.NetworkEventType, Action: DNSAction, Actor: events.Actor{ID: "c1", Attributes: good.Attributes()}},
		ev(DNSAction, map[string]string{"upstream": "10.0.0.1:53", "result": "lost", "rtt_ms": "1", "count": "1"}),
		ev(DNSAction, map[string]string{"upstream": "", "result": DNSOK, "rtt_ms": "1", "count": "1"}),
		ev(DNSAction, map[string]string{"upstream": "10.0.0.1:53", "result": DNSOK, "rtt_ms": "-1", "count": "1"}),
		ev(DNSAction, map[string]string{"upstream": "10.0.0.1:53", "result": DNSOK, "rtt_ms": "1", "count": "0"}),
		ev(DNSAction, map[string]string{"upstream": "10.0.0.1:53", "result": DNSOK, "rtt_ms": "x", "count": "1"}),
	}
	for i, m := range bad {
		if r, ok := DNSParse(m); ok {
			t.Errorf("bad %d parsed: %+v", i, r)
		}
	}
}
