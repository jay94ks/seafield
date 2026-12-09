// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"strconv"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestCheckBridgeMTU(t *testing.T) {
	member := func(node string, mtu int) Network { return Network{Node: node, Pools: []Subnet{{MTU: mtu}}} }
	// Lab B5 2026-12-07: two one-server mtu 1500 networks on jay3 and jay4.
	m := CheckBridgeMTU([]Network{member("jay3", 1500)}, []Network{member("jay4", 1500)})
	if m.Carries() || !m.Crosses || m.Need != sfcp.TUNUnderlayMTU(1500) || m.A != 1500 || m.B != 1500 {
		t.Fatalf("%+v", m)
	}
	reason := m.Reason()
	for _, want := range []string{"1500 and 1500", "at least " + strconv.Itoa(m.Need), "mtu " + strconv.Itoa(m.Fit())} {
		if !strings.Contains(reason, want) {
			t.Fatalf("%q lacks %q", reason, want)
		}
	}
	if fit := m.Fit(); sfcp.TUNUnderlayMTU(fit) != CommonUnderlayMTU || fit < 1280 {
		t.Fatalf("fit %d", fit)
	}
	// The larger MTU decides; the default TUN MTU fits.
	if m := CheckBridgeMTU([]Network{member("jay3", 1280)}, []Network{member("jay4", 1500)}); m.Carries() {
		t.Fatalf("%+v", m)
	}
	if m := CheckBridgeMTU([]Network{member("jay3", 1280)}, []Network{member("jay4", 1280), member("jay3", 1280)}); !m.Carries() || m.Reason() != "" {
		t.Fatalf("%+v", m)
	}
	// Two networks on the same one server: no TUN path, no check.
	if m := CheckBridgeMTU([]Network{member("jay3", 9000)}, []Network{member("jay3", 1500)}); !m.Carries() || m.Crosses || m.Need != 0 {
		t.Fatalf("%+v", m)
	}
}
