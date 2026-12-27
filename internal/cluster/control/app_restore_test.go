// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
)

func TestRestorePermitIsTheOwnersForTheStandingBinding(t *testing.T) {
	f, owner, q := permitDecodeFixture(t)
	want, err := f.p.AppBindingPermit(f.s, owner, q)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.p.AppRestorePermit(f.s, owner, q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Task != want.Task || got.Inputs != want.Inputs || got.ReadSet != want.ReadSet {
		t.Fatal("the restore permit reads something else than the binding permit", got, want)
	}
	if _, err = f.p.AppRestoreReads(f.s, owner, q, got); err != nil {
		t.Fatal(err)
	}
	other := owner
	other[0]++
	digest := q
	digest.Digest = sha256.Sum256([]byte("another binding"))
	revision := q
	revision.Task.Revision++
	for name, test := range map[string]struct {
		caller  [32]byte
		request AppBindingRequest
	}{"another server": {other, q}, "another binding": {owner, digest}, "another revision": {owner, revision}} {
		if _, err := f.p.AppRestorePermit(f.s, test.caller, test.request); !errors.Is(err, access.ErrDenied) {
			t.Error(name, "was not refused:", err)
		}
	}
	changed := got
	changed.ReadSet = sha256.Sum256([]byte("another read set"))
	if _, err = f.p.AppRestoreReads(f.s, owner, q, changed); !errors.Is(err, access.ErrDenied) {
		t.Error("a permit that does not match was not refused:", err)
	}
}

// restoreSecretFixture is a bound Task whose container reads the tenant's
// secret "data" from its environment.
func restoreSecretFixture(t *testing.T) (*backupCoreFixture, [32]byte, AppBindingRequest) {
	t.Helper()
	f := managedDNSTaskCoreFixture(t)
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := f.p.Vault(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := secrets.NewTree(f.p.Cluster, "tenant", "root")
	if err == nil {
		tree, err = tree.SetWriteProfile(c, "admin", tree.Revision(), secrets.WriteProfile{ID: "values", Node: "node-a", Key: owner, Enabled: true, Values: true})
	}
	if err == nil {
		tree, err = tree.Create(c, "admin", tree.Revision(), secrets.Object{ID: "data", Parent: "root", Kind: secrets.Secret, Reference: secrets.Reference{Profile: "values", Object: "tenant/data", Revision: 1, Keys: []string{"DB_PASSWORD"}}})
	}
	if err != nil {
		t.Fatal(err)
	}
	vault.Trees["tenant"] = tree
	writes, code := f.p.vaultCheckpoint(f.s, vault)
	if code != state.Applied {
		t.Fatal(code)
	}
	setVault(t, f, writes)
	task := managedDNSTaskCoreBegin(t, f, "first", "10.80.1.10", "first", func(input *deployment.Compose, _ *deployment.PlanningContext) {
		raw := "name: first\nservices:\n  web:\n    image: docker.io/library/php@sha256:" + strings.Repeat("a", 64) + "\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.10, aliases: [first]}}\n    x-sfc: {node: node-a, secrets: {env: [{source: db, name: DB_PASSWORD}]}}\n    secrets: [{source: db, target: /run/secrets/db}]\nnetworks:\n  lan: {external: true, name: services}\nsecrets:\n  db: {external: true, name: data, x-sfc: {key: DB_PASSWORD}}\n"
		parsed, err := deployment.ParseApp([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		*input = parsed
	})
	managedDNSTaskCoreSubmit(t, f, "first", deployment.ResourceKey("network-ref", "tenant", "first", "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	managedDNSTaskCoreSubmit(t, f, "first", task, false, state.Applied)
	managedDNSTaskCoreProgress(t, f, "first", "collect", task, nil)
	managedDNSTaskCoreSubmit(t, f, "first", deployment.ResourceKey("inputs", "tenant", "first", "web"), false, state.Applied)
	managedDNSTaskCoreProgress(t, f, "first", "collect", deployment.ResourceKey("inputs", "tenant", "first", "web"), nil)
	managedDNSTaskCoreProgress(t, f, "first", "bind-inputs", task, nil)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	o := f.s.Object(task)
	ref := deployment.ObjectRef{Key: task, Generation: o.Generation, Revision: o.Revision}
	b, ok := a.Binding(ref)
	if !ok {
		t.Fatal("no binding")
	}
	return f, owner, AppBindingRequest{Task: ref, Digest: b.Digest(), At: 10}
}

func TestRestorePermitRefusesAValueChangedSinceTheOriginal(t *testing.T) {
	f, owner, q := restoreSecretFixture(t)
	if _, err := f.p.AppRestorePermit(f.s, owner, q); err != nil {
		t.Fatal(err)
	}
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := f.p.Vault(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tree := vault.Trees["tenant"]
	o, _ := tree.Object("data")
	reference := o.Reference
	reference.Revision++
	tree, err = tree.PublishReference(c, "admin", "data", o.Revision, reference)
	if err != nil {
		t.Fatal(err)
	}
	vault.Trees["tenant"] = tree
	writes, code := f.p.vaultCheckpoint(f.s, vault)
	if code != state.Applied {
		t.Fatal(code)
	}
	setVault(t, f, writes)
	if _, err = f.p.AppRestorePermit(f.s, owner, q); !errors.Is(err, access.ErrDenied) {
		t.Fatal("the rotated secret was not refused:", err)
	}
	t.Log(err)
}

func setVault(t *testing.T, f *backupCoreFixture, writes map[string][]byte) {
	t.Helper()
	command := state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("vault-%d", f.s.Index()), Key: VaultKey, Expected: f.s.Object(VaultKey).Revision, Value: "fixture"}
	next, result, err := state.ApplyReduced(f.s, f.s.Index()+1, command, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	f.s = next
}

// The generation a takeover discarded keeps its binding until it is proven
// gone, but its values are not read again.
func TestRestorePermitRefusesADiscardedGeneration(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1, buildinfo.AppTakeoverAddressesV1}
	x.applyAllowed()
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	x.applyAllowed()
	apps, _, e := x.view()
	open := e.AbandonedOpen()
	if len(open) == 0 {
		t.Fatal("not taken over")
	}
	stage, _ := e.Stage(open[0])
	ref := deployment.ObjectRef{Key: open[0], Generation: stage.Abandoned.Result.Generation, Revision: stage.Abandoned.Result.Revision}
	b, ok := apps.Binding(ref)
	if !ok {
		t.Fatal("the discarded generation has no binding")
	}
	_, err := f.p.AppRestorePermit(f.s, [32]byte(x.key().Public().(ed25519.PublicKey)), AppBindingRequest{Task: ref, Digest: b.Digest(), At: 10})
	if !errors.Is(err, access.ErrDenied) || !strings.Contains(err.Error(), "discarded") {
		t.Fatal("the discarded generation was not refused:", err)
	}
}
