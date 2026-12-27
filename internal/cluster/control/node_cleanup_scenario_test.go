// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// closeAbandonedOriginals is the leader's side of an app retirement whose
// originals belong to a removed server a node cleanup let go: it dispatches
// the drain and delete itself and reports retire-abandoned in place of the
// owner's Gone, then lets the addresses go and finishes.
func (x *appScenario) closeAbandonedOriginals() { x.closeAbandonedOriginalsExcept(false) }

// closeAbandonedOriginalsExcept leaves the retained volume's target open when
// keepRetained is set, and then does not finish the retirement.
func (x *appScenario) closeAbandonedOriginalsExcept(keepRetained bool) {
	x.t.Helper()
	for round := 0; round < 32; round++ {
		_, i, _ := x.view()
		retirement, ok := i.Retirement()
		if !ok {
			x.t.Fatal("no retirement")
		}
		open := false
		for _, target := range retirement.Targets {
			if target.Closed {
				continue
			}
			if keepRetained && target.Original.Step.Retain {
				continue
			}
			open = true
			key := target.Original.Step.Key
			if !i.CanRetire(key) {
				continue
			}
			x.closeAbandoned(target)
			if plan, err := x.f.p.PlanNodeCleanup(x.f.s, x.f.session, 2, NodeCleanupQuery{Node: "node-b"}); err != nil && !errors.Is(err, access.ErrConflict) {
				// A conflict is the name taken again by a new server.
				x.t.Fatal("cleanup plan while the retirement goes on, after", key, err)
			} else {
				x.t.Logf("after %s: %+v", key, plan.Items)
			}
			break
		}
		if !open {
			break
		}
	}
	if keepRetained {
		return
	}
	x.report("retire-finish", "", &AppRetirementProgress{}, nil)
}

func (x *appScenario) closeAbandoned(target deployment.RetirementTarget) {
	x.t.Helper()
	key := target.Original.Step.Key
	if target.Original.Step.Owner == [32]byte{} {
		x.t.Fatal("scenario has an ownerless target", key)
	}
	phase := func(name string) {
		x.t.Helper()
		x.report("retire-send", key, &AppRetirementProgress{Phase: name}, nil)
		_, i, _ := x.view()
		m, ok := i.Removal(key, name)
		if !ok {
			x.t.Fatal("original removal absent", key, name)
		}
		if result := x.apply(m.Command); result.Code != state.Applied {
			x.t.Fatal("original closure mutation", key, name, result)
		}
		x.report("retire-collect", key, &AppRetirementProgress{Phase: name}, nil)
	}
	if target.Superseded || target.Original.Step.Retain {
		// A retained volume's data stays; its owner's receipt is stood for.
		x.report("retire-abandoned", key, &AppRetirementProgress{}, nil)
		return
	}
	phase("drain")
	x.report("retire-abandoned", key, &AppRetirementProgress{}, nil)
	phase("delete")
	_, i, _ := x.view()
	if _, proof := i.Removal(key, "proof"); proof {
		x.t.Fatal("an abandoned original wrote a proof", key)
	}
	a, _, _ := x.view()
	if allocations, _ := a.NetworkRetirementAllocations("tenant", x.app, key); len(allocations) != 0 {
		x.report("retire-addresses", key, &AppRetirementProgress{Phase: "abandon"}, nil)
		// With a DNS still open the report only fenced: it closes, and the
		// next one releases.
		held := func() []network.Allocation {
			a, _, _ := x.view()
			rows, _ := a.NetworkRetirementAllocations("tenant", x.app, key)
			return rows
		}
		if len(held()) != 0 {
			closeDNSConsumersOf(x.t, x.f, x, held)
			x.report("retire-addresses", key, &AppRetirementProgress{Phase: "abandon"}, nil)
			if len(held()) != 0 {
				x.t.Fatal("still held", held())
			}
		}
	}
}

// A server that runs an app is force-removed, then node cleanup and app down
// in either order: the app's retirement goes to the end without the owner's
// signature (the leader reports retire-abandoned and the addresses go), a
// retained volume's data stays with its record, a second cleanup lets the
// network member go, the name may be taken again, and the replay of every
// command on the starting snapshot gives the same state.
func TestNodeCleanupLetsAnAppOfARemovedServerRetire(t *testing.T) {
	for _, retained := range []bool{false, true} {
		for _, cleanupFirst := range []bool{true, false} {
			name := fmt.Sprintf("retainedVolume=%v/cleanupFirst=%v", retained, cleanupFirst)
			t.Run(name, func(t *testing.T) { removedServerAppRetires(t, retained, cleanupFirst, false) })
		}
	}
	// lab jay3 (2026-12-01): the name is taken again by a new server while the
	// retained volume's target is still open; the cleanup still stands for it.
	t.Run("nameTakenBeforeTheRetirementEnds", func(t *testing.T) { removedServerAppRetires(t, true, true, true) })
}

func removedServerAppRetires(t *testing.T, retained, cleanupFirst, rejoinEarly bool) {
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	resources, _ := f.p.Resources(f.s)
	limit, _ := resources.Quotas.Limit("", "node-b")
	expected := limit.Revision
	limit.Revision = 0
	limit.Capacity = workload.Resources{CPU: 4e9, Memory: 256 << 20}
	f.apply("b-quota", "set-node-quota", expected, limit, state.Applied)
	resources, _ = f.p.Resources(f.s)
	limit, _ = resources.Quotas.Limit("tenant", "node-b")
	expected = limit.Revision
	limit.Revision = 0
	limit.Capacity = workload.Resources{CPU: 4e9, Memory: 256 << 20}
	f.apply("b-quota-tenant", "set-node-quota", expected, limit, state.Applied)

	const app = "first"
	if retained {
		scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", App: app, ID: "data", Generation: 1}
		f.apply("b-data", "create-volume", 0, volumeFact(t, scope, "node-b", b), state.Applied)
	}
	managedDNSTaskCoreBegin(t, f, app, "10.80.2.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		if !retained {
			s := c.Services["web"]
			s.Sfc.Node = "node-b"
			c.Services["web"] = s
			return
		}
		doc := fmt.Sprintf("name: %s\nservices:\n  web:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.2.2, aliases: [web]}}\n    volumes: [{type: volume, source: data, target: /data}]\n    x-sfc: {node: node-b}\nnetworks:\n  lan: {external: true, name: services}\nvolumes:\n  data:\n    external: true\n    x-sfc: {node: node-b, uid: 10001, gid: 10001, mode: '0750'}\n", app, strings.Repeat("a", 64))
		parsed, err := deployment.ParseApp([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		*c = parsed
	})
	x := newAppScenario(t, f, app)
	x.node = b
	x.run()

	retireForTest(t, f, "node-b")
	x.node = f.node
	// The removal is the membership core's own commit; the replay starts
	// from the cluster as it stands once the server is gone.
	start, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	x.start, x.commands = start, nil
	cleanup := func(id string, wantTasks bool) {
		t.Helper()
		plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
		if err != nil || !plan.Valid() {
			t.Fatal("plan", plan, err)
		}
		tasks := 0
		for _, it := range plan.Items {
			if it.Kind == "task" && it.State == CleanupAbandon {
				tasks++
			}
		}
		if wantTasks && tasks == 0 {
			t.Fatalf("the cleanup does not let the task go: %+v", plan.Items)
		}
		x.change(id, NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key})
	}
	down := func() {
		t.Helper()
		_, i, _ := x.view()
		x.change("down", "down-app", i.Revision(), AppDown{Tenant: "tenant", App: app, Operation: "stop"})
	}
	if cleanupFirst {
		cleanup("cleanup-b", true)
		down()
	} else {
		down()
		if plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"}); err != nil || !plan.Valid() {
			t.Fatal("a cleanup plan while the app goes down", plan, err)
		}
		cleanup("cleanup-b", true)
	}
	if rejoinEarly {
		x.closeAbandonedOriginalsExcept(true)
		cleanup("cleanup-b2", false)
		newKey, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		invitation := NodeInvitation{Peer: config.Peer{ID: tid("node-b-new"), Name: "node-b", Key: hex.EncodeToString(newKey), Endpoint: "10.99.0.9:7443"}, JoinID: "join-rejoin"}
		// The same server with the same key never takes its name again: its
		// history stays, and the key stays out of the live ones.
		same := NodeInvitation{Peer: config.Peer{ID: tid("node-b-same"), Name: "node-b", Key: hex.EncodeToString(b.Public().(ed25519.PublicKey)), Endpoint: "10.99.0.8:7443"}, JoinID: "join-same"}
		f.apply("rejoin-same-key", "invite-node", 0, same, state.ConditionFailed)
		f.apply("rejoin-invite", "invite-node", 0, invitation, state.Applied)
		// The leader's runtime retires the removed server's originals only for
		// keys a cleanup let go; the new server of the name never counts.
		cleaned := f.p.cleanedKey(f.s)
		if !cleaned([32]byte(b.Public().(ed25519.PublicKey))) || cleaned([32]byte(newKey)) {
			t.Fatal("after the name was taken again the removed server's keys are no longer cleaned")
		}
	}
	x.closeAbandonedOriginals()
	_, i, _ := x.view()
	if _, retiring := i.Retirement(); retiring {
		t.Fatal("retirement did not finish")
	}
	if rejoinEarly {
		return
	}
	// What the retirement released lets the network member go in a second
	// cleanup; after it only data the cleanup keeps is left, so the name
	// may be taken again.
	cleanup("cleanup-b2", false)
	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Done {
		t.Fatalf("the name is not free after both cleanups: %+v %v", plan, err)
	}
	// After both cleanups only the books that keep a removed server's
	// records on purpose still name it.
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := d.Resolve("node-b")
	requireOnlyKeptNodeRefs(t, f.s, id, b.Public().(ed25519.PublicKey))
	if retained {
		kept := false
		for _, it := range plan.Items {
			kept = kept || it.Kind == "volume" && it.State == CleanupKept
		}
		if !kept {
			t.Fatalf("the retained volume is not kept: %+v", plan.Items)
		}
	}
	x.replay()
}

// A managed registry runs on a server that is force-removed: node cleanup
// closes the run in place of its owner's signatures. The run's volume
// consumer and budget return, the registry's volume and data stay, and the
// state decodes again.
func TestNodeCleanupClosesTheRegistryRunOfARemovedServer(t *testing.T) {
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
		f.apply("reg-quota-"+scope, "set-node-quota", expected, limit, state.Applied)
	}
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", ID: "data", Generation: 1, Registry: "private"}
	f.apply("reg-volume", "create-volume", 0, volumeFact(t, scope, "node-b", b), state.Applied)
	spec := registry.Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: "node-b", Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: scope, Enabled: true, Metadata: registry.MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 2, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
	f.apply("reg-put", "put-registry", 0, RegistryPut{spec}, state.Applied)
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
	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Valid() {
		t.Fatal("plan", plan, err)
	}
	found := false
	for _, it := range plan.Items {
		found = found || it.Kind == "registry-run" && it.State == CleanupAbandon
	}
	if !found {
		t.Fatalf("the cleanup does not let the registry run go: %+v", plan.Items)
	}
	f.apply("cleanup-b", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key}, state.Applied)

	book, err = f.p.Registries(f.s)
	if err != nil {
		t.Fatal("registries after cleanup", err)
	}
	entry, _ = book.Entry("tenant", "private")
	if entry.Active != nil || entry.Closed == nil || entry.Closed.Abandoned == 0 || entry.Closed.Gone.Signature != nil {
		t.Fatalf("run not closed as abandoned: %+v", entry.Closed)
	}
	v, _ := f.p.Volumes(f.s)
	volume := v.entries[volumeKey(scope)]
	if len(volume.State.Consumers()) != 0 || !volume.State.RetainsData() || volume.State.Deleted() {
		t.Fatal("the volume consumer did not return, or data was touched")
	}
	resources, _ := f.p.Resources(f.s)
	if _, held := resources.Quotas.Reservation(spec.BudgetKey()); held {
		t.Fatal("the closed registry still holds its budget")
	}
	if _, _, ok := f.p.abandonedBy(f.s, "registry/"+spec.Key(), 1); !ok {
		t.Fatal("no abandoned record for the run")
	}
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(raw); err != nil || f.p.Validate(f.s, f.s, state.Command{}) != nil {
		t.Fatal("state does not decode after cleanup", err)
	}
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := d.Resolve("node-b")
	requireOnlyKeptNodeRefs(t, f.s, id, b.Public().(ed25519.PublicKey))
	again, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !again.Done {
		t.Fatal("second plan", again, err)
	}
}
