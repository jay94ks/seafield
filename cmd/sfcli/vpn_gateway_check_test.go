// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestAGatewayWithoutAReadySfvdGetsOneWarningAndAReadyOneGetsNone(t *testing.T) {
	for _, c := range []struct {
		name string
		r    api.VPNKeyReply
		want string
	}{
		{"offline", api.VPNKeyReply{}, "not running there"},
		{"not reported", api.VPNKeyReply{Online: true}, "has not reported"},
		{"no wireguard", api.VPNKeyReply{Online: true, Reported: true, SFVD: "9.9", Protocols: []string{"openvpn"}}, "does not serve wireguard"},
		{"ready", api.VPNKeyReply{Online: true, Reported: true, Protocols: []string{"wireguard"}}, ""},
	} {
		got := gatewayWarnings("jay1", c.r)
		if c.want == "" {
			if len(got) != 0 {
				t.Fatalf("%s: %v", c.name, got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0], c.want) || !strings.Contains(got[0], "jay1") {
			t.Fatalf("%s: %v, want one naming jay1 and %q", c.name, got, c.want)
		}
	}
}
