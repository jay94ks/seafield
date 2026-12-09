// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

// A refused gateways.yaml says which gateway and field is wrong.
func TestGatewayValidateSaysWhatIsWrong(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.10")
	ok := Gateway{Enabled: true, Addresses: []netip.Addr{a}, Ports: []uint16{80}, Listeners: []Listener{{ID: "http", Address: "192.0.2.10:80"}}}
	if err := (GatewayConfiguration{Local: ok}).Validate(); err != nil {
		t.Fatal(err)
	}
	for want, g := range map[string]Gateway{
		"local: enabled needs listeners":                                   {Enabled: true, Addresses: ok.Addresses, Ports: ok.Ports},
		"local: enabled needs ports":                                       {Enabled: true, Addresses: ok.Addresses},
		"local: listener http: port 443 is not one of the gateway's ports": {Enabled: true, Addresses: ok.Addresses, Ports: ok.Ports, Listeners: []Listener{{ID: "http", Address: "192.0.2.10:443"}}},
		"local: a listener has no id":                                      {Addresses: ok.Addresses, Ports: ok.Ports, Listeners: []Listener{{Address: "192.0.2.10:80"}}},
	} {
		err := (GatewayConfiguration{Local: g}).Validate()
		if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
	err := ValidateLocalGateways(GatewayConfiguration{External: Gateway{AllowedSources: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}})
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "external: sources") {
		t.Fatal(err)
	}
}
