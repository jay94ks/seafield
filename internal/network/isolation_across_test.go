// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/google/nftables/expr"
	"github.com/jay94ks/seafield/internal/engine"
	"golang.org/x/sys/unix"
)

func acrossFixture(t *testing.T) (IsolationSpec, IsolationAcross, int) {
	t.Helper()
	s := managedIsolationFixture(t)
	index, other := -1, []netip.Prefix(nil)
	for i, b := range s.Bridges {
		if b.Tenant == "first" {
			index = i
		} else {
			other = append(other, b.Prefixes...)
		}
	}
	if index < 0 || len(other) == 0 {
		t.Fatal("fixture")
	}
	return s, IsolationAcross{Bridge: s.Bridges[index].Device, Tunnel: s.Tunnels[0].Device, Prefixes: other}, index
}

func TestIsolationAcrossNormalizes(t *testing.T) {
	s, a, _ := acrossFixture(t)
	without, _ := json.Marshal(s)
	again, err := NormalizeIsolation(s)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(again); string(raw) != string(without) {
		t.Fatal("no bridge changed the isolation bytes")
	}
	s.Across = []IsolationAcross{a, a}
	got, err := NormalizeIsolation(s)
	if err != nil || len(got.Across) != 1 {
		t.Fatal("across", got.Across, err)
	}
	for _, mutate := range []func(*IsolationAcross){
		func(a *IsolationAcross) { a.Bridge = "md9999999999aa" },
		func(a *IsolationAcross) { a.Tunnel = "mt9999999999aa" },
		func(a *IsolationAcross) { a.Prefixes = nil },
		func(a *IsolationAcross) { a.Prefixes = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")} },
		func(a *IsolationAcross) { a.Ports = []RoutePortRange{{First: 80, Last: 80}} },
		func(a *IsolationAcross) { a.Protocol = 1 },
		func(a *IsolationAcross) {
			a.Protocol, a.Ports = unix.IPPROTO_TCP, []RoutePortRange{{First: 90, Last: 80}}
		},
	} {
		bad := s
		b := a
		mutate(&b)
		bad.Across = []IsolationAcross{b}
		if _, err := NormalizeIsolation(bad); err == nil {
			t.Fatal("accepted", b)
		}
	}
}

// The bridge's exceptions sit before the other tenants' prefixes are
// dropped; a side that may not start gets only the reply-direction rule,
// and a side that may gets its protocol and port.
func TestIsolationAcrossRulesComeBeforeTheForeignDrop(t *testing.T) {
	s, a, index := acrossFixture(t)
	a.Start, a.Protocol, a.Ports = true, unix.IPPROTO_TCP, []RoutePortRange{{First: 80, Last: 80}}
	s.Across = []IsolationAcross{a}
	s, err := NormalizeIsolation(s)
	if err != nil {
		t.Fatal(err)
	}
	firewall := isolationRules(s)
	for _, direction := range []string{"out_", "in_"} {
		rules := firewall.rules[fmtIsolationChain(direction, index)]
		start, reply, drop := -1, -1, -1
		for i, rule := range rules {
			hasCt, hasPort, tunnel := false, false, false
			for _, e := range rule.Exprs {
				switch v := e.(type) {
				case *expr.Ct:
					hasCt = true
				case *expr.Payload:
					hasPort = hasPort || v.Base == expr.PayloadBaseTransportHeader
				case *expr.Cmp:
					tunnel = tunnel || string(v.Data[:min(len(v.Data), len(a.Tunnel))]) == a.Tunnel
				}
			}
			verdict := rule.Exprs[len(rule.Exprs)-1].(*expr.Verdict)
			switch {
			case tunnel && hasCt && reply < 0:
				reply = i
			case tunnel && hasPort && start < 0:
				start = i
			case verdict.Kind == expr.VerdictDrop && drop < 0:
				drop = i
			}
		}
		if reply < 0 || drop < 0 || reply > drop {
			t.Fatal(direction, "reply rule missing or after the foreign drop", reply, drop)
		}
		if direction == "out_" && (start < 0 || start > drop) {
			t.Fatal("this side may start but has no rule before the drop", start, drop)
		}
		if direction == "in_" && start >= 0 {
			t.Fatal("the other side may not start, yet has a start rule")
		}
	}
}

// In an isolated namespace: the kernel takes the bridge exceptions, reads
// them back exactly, and the table moves to and from them in place.
func TestRealBoundaryIsolationAcross(t *testing.T) {
	host, authority := os.Getenv("SFC_KERNEL_HOST_NETNS"), os.Getenv("SFC_KERNEL_TEST_OWNER")
	if host == "" {
		t.Skip("owned isolated network namespace and prior rollback plan required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || authority == "" || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	plain, a, _ := acrossFixture(t)
	plain.Owner = engine.Owner(sha256.Sum256([]byte(authority+"/cluster")), sha256.Sum256([]byte(authority+"/node")))
	if plain, err = NormalizeIsolation(plain); err != nil {
		t.Fatal(err)
	}
	a.Start, a.Accept, a.Protocol, a.Ports = true, false, unix.IPPROTO_TCP, []RoutePortRange{{First: 80, Last: 80}, {First: 8000, Last: 8100}}
	bridged := plain
	bridged.Across = []IsolationAcross{a}
	if bridged, err = NormalizeIsolation(bridged); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, candidate := range []IsolationSpec{bridged, plain} {
			if RemoveIsolation(context.Background(), candidate) == nil {
				break
			}
		}
	})
	if err := ApplyIsolation(ctx, nil, plain, true); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIsolation(ctx, &plain, bridged, false); err != nil {
		t.Fatal("open the bridge", err)
	}
	if err := ApplyIsolation(ctx, nil, bridged, false); err != nil {
		t.Fatal("readback with the bridge", err)
	}
	if err := ApplyIsolation(ctx, &bridged, plain, false); err != nil {
		t.Fatal("close the bridge", err)
	}
	if err := RemoveIsolation(ctx, plain); err != nil {
		t.Fatal(err)
	}
}
