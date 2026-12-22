// SPDX-License-Identifier: Apache-2.0

package l4route_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/l4route"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func compile(t *testing.T, k tree.Kind, config string, exact bool) ([]string, error) {
	t.Helper()
	r, ok := tree.Lookup(k)
	if !ok {
		t.Fatal(k, "is not registered")
	}
	_, warnings, err := r.Compile(json.RawMessage(config), nil, exact)
	return warnings, err
}

func TestKindsAreRegisteredWithTheirFeatures(t *testing.T) {
	for k, want := range map[tree.Kind]buildinfo.Feature{l4route.TCP: buildinfo.IngressTCPV1, l4route.UDP: buildinfo.IngressUDPV1, l4route.Passthrough: buildinfo.IngressPassthroughV1, l4route.VPN: buildinfo.IngressVPNV1} {
		if _, ok := tree.Lookup(k); !ok {
			t.Fatal(k, "is not registered")
		}
		f, uses, err := control.RoutableFeature(k)
		if err != nil || !uses || f != want {
			t.Fatal(k, f, uses, err)
		}
		if buildinfo.Baseline(want) || !buildinfo.Own.Has(want) {
			t.Fatal(k, "must be announced and not baseline")
		}
	}
}

func TestConfigIsChecked(t *testing.T) {
	for _, c := range []struct {
		k      tree.Kind
		config string
		ok     bool
	}{
		{l4route.TCP, ``, true},
		{l4route.TCP, `{}`, true},
		{l4route.TCP, `{"Sources":["10.0.0.0/8","2001:db8::/32"],"Limits":{"Connections":100,"PerClient":4}}`, true},
		{l4route.UDP, `{"Limits":{"Flows":10,"PPS":500}}`, true},
		{l4route.Passthrough, `{"Sources":["10.0.0.0/8"],"Limits":{"Connections":10,"PerClient":2}}`, true},
		{l4route.Passthrough, `{"Sources":["nope"]}`, false},
		{l4route.Passthrough, `{"Limits":{"Connections":-1}}`, false},
		{l4route.TCP, `{"Sources":["10.0.0.1"]}`, false},
		{l4route.TCP, `{"Sources":["not-a-cidr"]}`, false},
		{l4route.TCP, `{"Limits":{"Connections":-1}}`, false},
		{l4route.TCP, `{"Limits":{"Connections":2000000}}`, false},
		{l4route.UDP, `{"Limits":{"PPS":-5}}`, false},
		{l4route.UDP, `{"Limits":{"Flows":9999999}}`, false},
		{l4route.TCP, `{"Limits":{"Flows":1}}`, false}, // a udp key on a tcp seat
		{l4route.TCP, `[1]`, false},
	} {
		_, err := compile(t, c.k, c.config, true)
		if (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.k, c.config, err)
		}
	}
	many := make([]string, l4route.MaxSources+1)
	for i := range many {
		many[i] = "10.0.0.0/8"
	}
	raw, _ := json.Marshal(map[string]any{"Sources": many})
	if _, err := compile(t, l4route.TCP, string(raw), true); err == nil {
		t.Error("too many sources were accepted")
	}
}

// An exact tag refuses a key it does not know; one that follows the latest
// ignores it with a warning.
func TestUnknownKeysFollowTheTag(t *testing.T) {
	_, err := compile(t, l4route.TCP, `{"Future":1}`, true)
	if tree.CodeOf(err) != tree.CodeConfigUnknown {
		t.Fatal(err)
	}
	warnings, err := compile(t, l4route.TCP, `{"Future":1,"Sources":["10.0.0.0/8"]}`, false)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "ingress/tcp:v1") {
		t.Fatal(warnings, err)
	}
}

// A seat never meets an HTTP request: its handler says so.
func TestHandlerRefusesHTTP(t *testing.T) {
	r, _ := tree.Lookup(l4route.UDP)
	h, _, err := r.Compile(nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(&tree.Request{}); err != l4route.ErrNoHTTP {
		t.Fatal(err)
	}
}

// A VPN seat names its virtual app; sources are the seat's client ranges.
func TestVPNConfigNamesItsApp(t *testing.T) {
	for config, ok := range map[string]bool{
		`{"App":"vpn"}`:                          true,
		`{"App":"vpn","Sources":["10.0.0.0/8"]}`: true,
		``:                                       false,
		`{}`:                                     false,
		`{"App":""}`:                             false,
		`{"App":"vpn","Sources":["not-a-cidr"]}`: false,
		`{"App":"vpn","Limits":{"Flows":1}}`:     false,
		`{"App":"` + strings.Repeat("a", 65) + `"}`: false,
	} {
		_, err := compile(t, l4route.VPN, config, true)
		if (err == nil) != ok {
			t.Errorf("%q: %v", config, err)
		}
	}
}
