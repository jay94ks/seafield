// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// rotateNodeKey installs next as node's key in place of old (node
// rotate-key, the same reports sfcd sends).
func rotateNodeKey(t *testing.T, f *backupCoreFixture, node, operation string, old, next ed25519.PrivateKey) {
	t.Helper()
	// The session that asks for the rotation is issued by another voter
	// (as in TestNetworkChangeCurrentNodeKeepsOriginalSourceThroughTwoIdentityRotations).
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	_, configuration := cleanupControlIssuer(t, f)
	d, _ := f.p.Members(f.s)
	nodeCoreReport(t, f, MemberReport{Action: "configuration", Node: "node-a", Expected: d.Revision, Configuration: &configuration}, state.Applied)
	d, _ = f.p.Members(f.s)
	entry, _ := d.Entry(node)
	f.apply(operation, "rotate-node-identity", entry.Revision, NodeIdentityChange{ID: node, Operation: operation}, state.Applied)
	proof := lifecycle.IdentityProof{Schema: 1, Cluster: f.p.Cluster, Node: node, Operation: operation, Old: [32]byte(old.Public().(ed25519.PublicKey)), New: [32]byte(next.Public().(ed25519.PublicKey)), Prepared: [32]byte{7}}
	proof.OldSignature = ed25519.Sign(old, lifecycle.IdentityProofBytes(proof))
	proof.NewSignature = ed25519.Sign(next, lifecycle.IdentityProofBytes(proof))
	for _, action := range []string{"identity-prepared", "identity-activate", "identity-installed"} {
		signer := old
		if action == "identity-installed" {
			signer = next
		}
		d, _ = f.p.Members(f.s)
		r := MemberReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(signer.Public().(ed25519.PublicKey)), Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(MembersKey).Revision, RequestID: operation + "/" + action, Action: action, Node: node, Operation: operation, Expected: d.Revision}
		if action == "identity-prepared" {
			r.Identity = &proof
		}
		r.Signature = ed25519.Sign(signer, MemberReportBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		updated, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != state.Applied {
			t.Fatal(operation, action, result, err)
		}
		f.s = updated
	}
}

func applyReport(t *testing.T, f *backupCoreFixture, cmd state.Command) state.Code {
	t.Helper()
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	f.s = next
	return result.Code
}

// A system network member keeps the key its server joined with. After node
// rotate-key (lab NK4, jay2) the server's current key drains it and reports
// its leave on a closure the earlier key signed. The entry names
// NetworkRotatedClosureV1, so a build without it refuses the leave as
// before; a closure of a key that is not the server's is refused.
func TestSystemNetworkMemberLeavesAfterItsServerRotatedKey(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	networks := func() tenancy.Networks {
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return r.Networks
	}
	systemReport(t, f, f.node, "node-a", "use", true, networks().Revision(), nil, state.Applied)
	systemReport(t, f, b, "node-b", "join", false, networks().Revision(), nil, state.Applied)
	old := f.node
	next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{231}, ed25519.SeedSize))
	rotateNodeKey(t, f, "node-a", "system-rotate", old, next)
	oldKey, nextKey := [32]byte(old.Public().(ed25519.PublicKey)), [32]byte(next.Public().(ed25519.PublicKey))

	// node-a, the only user, stops: each member drains.
	systemReport(t, f, next, "node-a", "use", false, networks().Revision(), nil, state.Applied)
	var member tenancy.Network
	for _, m := range networks().SystemMembers() {
		if m.Node == "node-a" {
			member = m
		}
	}
	if member.Owner != oldKey {
		t.Fatal("the member's owner moved with the rotation")
	}
	// the earlier key no longer reports for node-a
	systemReport(t, f, old, "node-a", "drain", false, member.Revision, nil, state.Forbidden)
	systemReport(t, f, next, "node-a", "drain", false, member.Revision, nil, state.Applied)
	member, _ = networks().Network("", member.ID)

	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Network: member.ID, Node: member.Node, Owner: member.Owner, Generation: member.Generation, Revision: member.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(old, tenancy.NetworkClosureBytes(closure))
	report := func(signer ed25519.PrivateKey, c tenancy.NetworkClosure) state.Command {
		r := SystemNetworkReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(signer.Public().(ed25519.PublicKey)), Node: "node-a", Action: "leave", Expected: member.Revision, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(ResourcesKey).Revision, Closure: &c}
		r.Signature = ed25519.Sign(signer, SystemNetworkReportBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	cmd := report(next, closure)
	if cmd.Features != (buildinfo.Features{}) {
		t.Fatal("a rotated closure named a feature: it is the 0.1.0 baseline")
	}
	// the earlier key cannot report it itself
	if code := applyReport(t, f, report(old, closure)); code != state.Forbidden {
		t.Fatal("the earlier key reported for the server", code)
	}
	// a closure by a key that was never the server's
	_, foreign, _ := ed25519.GenerateKey(nil)
	forged := closure
	forged.Owner = [32]byte(foreign.Public().(ed25519.PublicKey))
	forged.Signature = ed25519.Sign(foreign, tenancy.NetworkClosureBytes(forged))
	if code := applyReport(t, f, report(next, forged)); code != state.Forbidden {
		t.Fatal("a foreign closure owner was taken", code)
	}
	// the current key over the earlier key's own closure leaves
	if code := applyReport(t, f, report(next, closure)); code != state.Applied {
		t.Fatal("rotated leave", code)
	}
	if _, found := networks().Network("", member.ID); found {
		t.Fatal("the member stayed")
	}
	for _, kind := range []string{"bridge", "tun"} {
		if f.s.Object(systemSource(kind, "node-a")).Present {
			t.Fatal("source kept after leave", kind)
		}
	}
	// a closure of the reporter itself names no feature
	plain := closure
	plain.Owner = nextKey
	if cmd := report(next, plain); cmd.Features != (buildinfo.Features{}) {
		t.Fatal("an own closure named the feature")
	}
}

// The same for a workspace network a user drained: the server's current
// key reports the leave on its earlier key's closure.
func TestNetworkLeaveReportAfterItsServerRotatedKey(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	lone := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.81.1.0/24", "10.81.1.1")}}}
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), lone, state.Applied)
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-join", "join-tun-network", r.Networks.Revision(), NetworkJoin{Tenant: "tenant", Name: "edge", Member: tenancy.TUNNode{Node: "node-b", Pools: pool("10.81.2.0/24", "10.81.2.1")}}, state.Applied)
	member := func() tenancy.Network {
		r, _ := f.p.Resources(f.s)
		for _, n := range r.Networks.AllNetworks() {
			if n.Logical == "edge" && n.Node == "node-b" {
				return n
			}
		}
		t.Fatal("no member on node-b")
		return tenancy.Network{}
	}
	next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{232}, ed25519.SeedSize))
	rotateNodeKey(t, f, "node-b", "edge-rotate", b, next)
	m := member()
	managedDNSChange(t, f, "edge-drain-b", "drain-network", m.Revision, NetworkSelection{Tenant: "tenant", ID: m.ID}, state.Applied)
	m = member()
	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Tenant: "tenant", Network: m.ID, Node: m.Node, Owner: m.Owner, Generation: m.Generation, Revision: m.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(b, tenancy.NetworkClosureBytes(closure))
	rep := NetworkLeaveReport{Schema: 1, Kind: "network-leave", Cluster: f.p.Cluster, Reporter: [32]byte(next.Public().(ed25519.PublicKey)), Expected: m.Revision, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(ResourcesKey).Revision, Closure: closure}
	rep.Signature = ed25519.Sign(next, NetworkLeaveReportBytes(rep))
	raw, _ := json.Marshal(rep)
	if _, err := f.p.ResolveNetworkLeaveReport(f.s, rep.Reporter, raw); err != nil {
		t.Fatal("resolve", err)
	}
	cmd, err := rep.Command()
	if err != nil {
		t.Fatal(err)
	}
	if code := applyReport(t, f, cmd); code != state.Applied {
		t.Fatal("rotated leave", code)
	}
	r, _ = f.p.Resources(f.s)
	if _, ok := r.Networks.Network("tenant", m.ID); ok {
		t.Fatal("the drained member stayed")
	}
}
