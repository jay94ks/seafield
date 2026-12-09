// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// A server stops using the system network while another member drains (lab
// jay3 use off next to jay2's draining member). The route rewrite keeps
// the draining member drained once the report sets KeepDrain, which names
// NetworkDrainedTunnelsV1; an entry without it keeps the old verdict
// (the projection refuses the rewrite that dropped the drain).
func TestSystemUseOffKeepsADrainingMemberDrained(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	networks := func() tenancy.Networks {
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return r.Networks
	}
	systemReport(t, f, f.node, "node-a", "use", true, networks().Revision(), nil, state.Applied)
	systemReport(t, f, f.node, "node-a", "use", false, networks().Revision(), nil, state.Applied)
	m := networks().SystemMembers()[0]
	systemReport(t, f, f.node, "node-a", "drain", false, m.Revision, nil, state.Applied)
	systemReport(t, f, b, "node-b", "use", true, networks().Revision(), nil, state.Applied)

	report := func(keep bool) state.Command {
		r := SystemNetworkReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(b.Public().(ed25519.PublicKey)), Node: "node-b", Action: "use", Expected: networks().Revision(), Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(ResourcesKey).Revision, KeepDrain: keep}
		r.Signature = ed25519.Sign(b, SystemNetworkReportBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	old := report(false)
	if old.Features != (buildinfo.Features{}) {
		t.Fatal("a report without KeepDrain named a feature")
	}
	if code := applyReport(t, f, old); code != state.Invalid {
		t.Fatal("the old rewrite changed its verdict", code)
	}
	cmd := report(true)
	if cmd.Features != (buildinfo.Features{}) {
		t.Fatal("KeepDrain named a feature: it is the 0.1.0 baseline")
	}
	if code := applyReport(t, f, cmd); code != state.Applied {
		t.Fatal("use off next to a draining member", code)
	}
	if users := networks().SystemPolicy().Users; len(users) != 0 {
		t.Fatal("users", users)
	}
	tun, err := network.DecodeTunnel(f.s.Object(systemSource("tun", "node-a")).Value)
	if err != nil || !tun.Lifecycle.Drain {
		t.Fatal("the draining member's TUN lost its drain", err)
	}
	// KeepDrain belongs to route rewrites only.
	bad := SystemNetworkReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Node: "node-a", Action: "drain", Expected: m.Revision, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(ResourcesKey).Revision, KeepDrain: true}
	bad.Signature = ed25519.Sign(f.node, SystemNetworkReportBytes(bad))
	badCmd, _ := bad.Command()
	if code := applyReport(t, f, badCmd); code != state.Forbidden {
		t.Fatal("KeepDrain on drain", code)
	}
}
