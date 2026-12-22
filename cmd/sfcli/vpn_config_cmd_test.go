// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestPrintVPNConfig(t *testing.T) {
	page := control.VPNPage{
		Addresses: []control.VPNAddress{{App: "vpn", Credential: "phone", Address: "10.8.0.2/32"}},
		Config: &control.VPNConfigView{Routes: []string{"10.20.1.0/24", "10.8.0.0/24"}, Entrances: []control.VPNEntranceView{
			{Node: "a", KeyID: "ka", PublicKey: "PUBA", Port: 51820, Addresses: []string{"203.0.113.7"}},
			{Node: "b", Reasons: []string{control.VPNReasonNoAddress}},
			{Node: "c", KeyID: "kc", PublicKey: "PUBC", Port: 51821, Addresses: []string{"2001:db8::1"}},
		}}}
	var out bytes.Buffer
	if err := printVPNConfig(&out, page, "vpn", "phone"); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"Endpoint = 203.0.113.7:51820", "Endpoint = [2001:db8::1]:51821", "PublicKey = PUBA", "Address = 10.8.0.2/32", "AllowedIPs = 10.20.1.0/24, 10.8.0.0/24", "PrivateKey = <your private key>", "# left out: b: " + control.VPNReasonNoAddress} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Count(s, "[Peer]") != 2 {
		t.Fatal(s)
	}
	// no reserved address, or nothing ready: an error and no settings.
	if printVPNConfig(&bytes.Buffer{}, page, "vpn", "tablet") == nil {
		t.Fatal("a key without an address must be refused")
	}
	page.Config.Entrances = page.Config.Entrances[1:2]
	out.Reset()
	if err := printVPNConfig(&out, page, "vpn", "phone"); err == nil || out.Len() != 0 || !strings.Contains(err.Error(), control.VPNReasonNoAddress) {
		t.Fatal(err, out.String())
	}
}
