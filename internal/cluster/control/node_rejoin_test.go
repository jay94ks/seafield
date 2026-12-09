// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A removed server's name is free at once: a new server takes it under a
// new id with no cleanup first, the old server's records (registry run,
// volume, quota) stay under its own id, and the state decodes again
// (devel/design/node-internal-id.md).
func TestRemovedNameIsTakenUnderANewID(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageRegistry)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	bKey := [32]byte(b.Public().(ed25519.PublicKey))
	for _, scope := range []string{"", "tenant"} {
		resources, _ := f.p.Resources(f.s)
		limit, _ := resources.Quotas.Limit(scope, "node-b")
		expected := limit.Revision
		limit.Revision, limit.Owner = 0, bKey
		limit.Capacity = workload.Resources{CPU: 100, Memory: 1 << 30}
		limit.MaxConsumers = 8
		f.apply("rejoin-quota-"+scope, "set-node-quota", expected, limit, state.Applied)
	}
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", ID: "data", Generation: 1, Registry: "private"}
	f.apply("rejoin-volume", "create-volume", 0, volumeFact(t, scope, "node-b", b), state.Applied)
	spec := registry.Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: "node-b", Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: scope, Enabled: true, Metadata: registry.MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 2, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
	f.apply("rejoin-put", "put-registry", 0, RegistryPut{spec}, state.Applied)
	book, err := f.p.Registries(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := book.Entry("tenant", "private")
	report := RegistryReport{Schema: 1, Cluster: f.p.Cluster, Reporter: bKey, Tenant: "tenant", ID: "private", Action: "reserve", SpecRevision: entry.Revision, Generation: 1, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(RegistriesKey).Revision, Index: f.s.Index(), At: 3}
	report.Signature = ed25519.Sign(b, RegistryReportBytes(report))
	cmd, err := report.Command()
	if err != nil {
		t.Fatal(err)
	}
	var result state.Result
	if f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch); err != nil || result.Code != state.Applied {
		t.Fatal("reserve", result, err)
	}
	retireForTest(t, f, "node-b")

	newKey, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	invitation := NodeInvitation{Peer: config.Peer{ID: tid("node-b2"), Name: "node-b", Key: hex.EncodeToString(newKey), Endpoint: "10.99.0.9:7443"}, JoinID: "join-rejoin"}
	f.apply("rejoin-invite", "invite-node", 0, invitation, state.Applied)

	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal("members after the invitation", err)
	}
	current, _ := d.Entry(tid("node-b2"))
	if id, live := d.Live("node-b"); !live || id != tid("node-b2") || current.Peer.Key != invitation.Peer.Key {
		t.Fatal("the name does not lead to the new server", id)
	}
	if !d.ResourceKeyForNode("node-b", bKey) || !d.HistoricalMemberKey(bKey) || d.MemberKey(bKey) {
		t.Fatal("the old server lost its history or kept authority")
	}
	if _, err := f.p.Registries(f.s); err != nil {
		t.Fatal("registries after the rejoin", err)
	}
	resources, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal("resources after the rejoin", err)
	}
	// The old server's limit stays under its own id.
	if global, ok := resources.Quotas.Limit("", "node-b"); !ok || global.Owner != bKey || global.Capacity.CPU != 100 {
		t.Fatal("the old server's limit was lost", global)
	}
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(raw); err != nil || f.p.Validate(f.s, f.s, state.Command{}) != nil {
		t.Fatal("state does not decode after the rejoin", err)
	}
}
