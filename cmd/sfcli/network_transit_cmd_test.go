// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
)

// The administrator's transit permit commands against a real one-node
// cluster: an empty list, a usage error before anything is sent, and the
// committed reason of a refused grant.
func TestNetworkTransitPermitListGrantRefusal(t *testing.T) {
	n := newCLINode(t, "lab")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	list := n.run(0, "network", "transit-permit", "ls")
	if strings.Contains(list, "node") {
		t.Fatal("an empty book lists a relay:", list)
	}
	// RELAY and two MEMBERs are the least a grant takes.
	n.run(2, "-y", "network", "transit-permit", "grant", "--rate", "10Mbit", "--control", "node", "node")
	// No rate, or a permit that carries nothing, is a usage error.
	n.run(2, "-y", "network", "transit-permit", "grant", "--control", "a", "b", "c")
	n.run(2, "-y", "network", "transit-permit", "grant", "--rate", "10Mbit", "a", "b", "c")
	n.run(2, "-y", "network", "transit-permit", "revoke")
	// A relay that lists itself is refused, with its reason.
	var out, diag bytes.Buffer
	if code := run([]string{"-y", "network", "transit-permit", "grant", "--rate", "10Mbit", "--control", "node", "node", "node"}, &out, &diag); code == 0 {
		t.Fatal("a relay carrying itself was accepted:", out.String())
	}
	if text := out.String() + diag.String(); !strings.Contains(text, "named twice") && !strings.Contains(text, "carry itself") {
		t.Fatal("the refusal gives its reason:", out.String(), diag.String())
	}
	// Nothing was granted.
	if list = n.run(0, "network", "transit-permit", "ls"); strings.Contains(list, "node") {
		t.Fatal(list)
	}
}

func TestParseTransitRate(t *testing.T) {
	for in, want := range map[string]uint32{"10Mbit": 1_250_000, "500Kbit": 62_500, "2Gbit": 250_000_000, "1MB": 1_000_000, "64KB": 64_000, "800bit": 100, "7B": 7} {
		if got, err := parseTransitRate(in); err != nil || got != want {
			t.Fatalf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "10", "Mbit", "-1Mbit", "0Mbit", "abcMbit", "11Gbit", "0.5B"} {
		if _, err := parseTransitRate(bad); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
}

// `network transit` checks its words before anything is sent, and a network
// that does not exist is refused by the cluster.
func TestNetworkTransitUsageAndUnknownNetwork(t *testing.T) {
	n := newCLINode(t, "lab")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	n.run(2, "-y", "network", "transit", "mesh")
	n.run(2, "-y", "network", "transit", "mesh", "sometimes")
	n.run(2, "-y", "network", "transit", "mesh", "off", "node")
	n.run(2, "-y", "network", "transit", "mesh", "auto", "node")
	n.run(2, "-y", "network", "transit", "mesh", "exit")
	var out, diag bytes.Buffer
	if code := run([]string{"-y", "network", "transit", "mesh", "auto"}, &out, &diag); code == 0 {
		t.Fatal("a relay setting on a network that does not exist was accepted:", out.String())
	}
}
