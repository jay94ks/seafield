// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// An entrance gets a key only from a node whose sfvd is there, serves
// WireGuard and holds a key; every other answer says why it is left out.
func TestApplyEntranceKey(t *testing.T) {
	good := api.VPNKeyReply{Online: true, Reported: true, Current: "kid", PublicKey: "PUB", SFVD: "0.2.0", Protocols: []string{"wireguard"}}
	for name, tc := range map[string]struct {
		r    api.VPNKeyReply
		why  string
		keyd bool
	}{
		"ok":               {good, "", true},
		"offline":          {api.VPNKeyReply{PublicKey: "PUB", Current: "kid", Protocols: []string{"wireguard"}}, control.VPNReasonOffline, false},
		"no protocol":      {api.VPNKeyReply{Online: true, Reported: true, Current: "kid", PublicKey: "PUB", Protocols: []string{"openvpn"}}, control.VPNReasonProtocol, false},
		"not reported yet": {api.VPNKeyReply{Online: true, Protocols: []string{"wireguard"}}, control.VPNReasonNotReported, false},
		"no key":           {api.VPNKeyReply{Online: true, Reported: true, Protocols: []string{"wireguard"}}, control.VPNReasonNoKey, false},
	} {
		e := control.VPNEntranceView{Node: "a"}
		why, ok := applyEntranceKey(&e, tc.r)
		if why != tc.why || ok != tc.keyd || (e.PublicKey != "") != tc.keyd {
			t.Fatalf("%s: why=%q ok=%v entrance=%+v", name, why, ok, e)
		}
	}
	e := control.VPNEntranceView{Node: "a"}
	applyEntranceKey(&e, good)
	if e.KeyID != "kid" || e.PublicKey != "PUB" || e.SFVD != "0.2.0" {
		t.Fatalf("%+v", e)
	}
}
