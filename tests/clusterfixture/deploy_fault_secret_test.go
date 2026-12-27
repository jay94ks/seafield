// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/tests/vaultfixture"
)

// withVault gives every node the values backend of one real Vault, which
// listens where the nodes' namespaces reach it.
func withVault(t *testing.T) Option {
	var v *vaultfixture.Vault
	var token string
	return func(n *Node) {
		t.Helper()
		// A run that asks for the deploy fault tests has to run them.
		if os.Getenv("SFC_VAULT_TEST_BINARY") == "" {
			t.Fatal("the deploy fault tests need SFC_VAULT_TEST_BINARY")
		}
		if v == nil {
			host, _, err := net.SplitHostPort(n.Config.Node.Listen)
			if err != nil {
				t.Fatal(err)
			}
			v = vaultfixture.OpenOn(t, host)
			v.API("PUT", "sys/policies/acl/sfc-app", map[string]any{"policy": `path "kv/data/tenant/*" { capabilities = ["create","update","read"] }`}, nil, v.Admin)
			var issued struct {
				Auth struct {
					Token string `json:"client_token"`
				} `json:"auth"`
			}
			v.API("POST", "auth/token/create", map[string]any{"policies": []string{"sfc-app"}, "no_default_policy": true, "ttl": "1h", "renewable": false}, &issued, v.Admin)
			token = filepath.Join(v.Root, "token")
			if err := os.WriteFile(token, []byte(issued.Auth.Token), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		n.Config.Vaults = append(n.Config.Vaults, config.VaultBackend{Realm: "shop", Profile: "values", Address: v.Address, Mount: "kv", Prefix: "tenant", CAFile: v.CAFile, TokenFile: token, Values: true})
	}
}

// approve plans the approvals of a begin-app for its secrets, as sfcli does
// between signing the deploy and sending it.
func (p *prod) approve(node int, op control.UserOperation) error {
	if op.Change.Action != "begin-app" {
		return nil
	}
	b, err := deployment.DecodeBlueprint(p.artifact)
	if err != nil {
		return err
	}
	uses, err := b.ApprovalUses(op.Session.Key)
	if err != nil {
		return err
	}
	client, session := p.c.AdminSession()
	for realm := range uses {
		if _, err := client.PlanVaultApprovals(p.ctx, p.c.Peer(node), session, "shop", control.VaultApprovalPlanRequest{Realm: realm, ID: "compose/deploy", Origin: &op}); err != nil {
			return fmt.Errorf("approval plan: %w", err)
		}
	}
	return nil
}

// secret stores the tenant's secret "data" through the first node.
func (p *prod) secret() {
	t, c := p.t, p.c
	t.Helper()
	tree := func() secrets.Tree {
		v, err := c.Policy.Vault(c.State())
		if err != nil {
			t.Fatal(err)
		}
		return v.Trees["shop"]
	}
	c.Change(0, "vault-init", "vault-init", 0, control.VaultRealm{Realm: "shop", Root: "root"})
	c.Change(0, "vault-profile", "vault-set-profile", tree().Revision(), control.VaultProfile{Realm: "shop", Profile: secrets.WriteProfile{ID: "values", Node: prodIDs[0], Key: c.Nodes[0].Key, Enabled: true, Values: true}})
	p.store("data", "root", "DB_PASSWORD")
}

// store creates the secret id with one key and writes its value.
func (p *prod) store(id, parent, key string) {
	t, c := p.t, p.c
	t.Helper()
	tree := func() secrets.Tree {
		v, err := c.Policy.Vault(c.State())
		if err != nil {
			t.Fatal(err)
		}
		return v.Trees["shop"]
	}
	c.Change(0, "vault-"+id, "vault-create", tree().Revision(), control.VaultObject{Realm: "shop", Object: secrets.Object{ID: id, Parent: parent, Kind: secrets.Secret, Reference: secrets.Reference{Profile: "values", Object: "tenant/" + id, Keys: []string{key}}}})
	q := secrets.WriteRequest{ID: id + "-write", Object: id, Profile: "values", ProviderObject: "tenant/" + id, Kind: secrets.ValueWrite, Keys: []string{key}, Epoch: tree().WriteEpoch()}
	c.Change(0, q.ID+"-prepare", "vault-prepare-write", tree().Revision(), control.VaultWrite{Realm: "shop", Request: q})
	c.Change(0, q.ID+"-dispatch", "vault-dispatch-write", tree().Revision(), control.VaultWriteAction{Realm: "shop", ID: q.ID, Epoch: q.Epoch})
	client, session := c.AdminSession()
	reply, err := client.WriteVault(p.ctx, c.Peer(0), session, userauth.SecretRequest{Realm: "shop", ID: q.ID, Mode: "execute", Values: map[string][]byte{key: []byte("private-" + id + "-value")}})
	if err != nil || reply.VaultObservation == nil || reply.VaultObservation.Outcome != reconcile.EffectApplied {
		t.Fatal("secret write", err)
	}
	c.Change(0, q.ID+"-observe", "vault-observe-write", tree().Revision(), control.VaultObserve{Observation: *reply.VaultObservation})
	record, _ := tree().Write(q.ID)
	c.Change(0, q.ID+"-publish", "vault-publish-write", tree().Revision(), control.VaultWriteAction{Realm: "shop", ID: q.ID, Epoch: q.Epoch, ObjectRevision: record.ExpectedObjectRevision})
}

// inputs lists the private input objects the app has in the cluster.
func (p *prod) inputs() []string {
	var out []string
	for key, object := range p.c.State().Objects("workload/inputs/shop/") {
		raw, _ := json.Marshal(object.Generation)
		out = append(out, key+"@"+string(raw))
	}
	return out
}

// restart restarts the containers of the app that their servers have
// reported, and waits until each restart has ended.
func (p *prod) restart(id string) {
	t, c := p.t, p.c
	t.Helper()
	p.restarts.Store(true)
	done := 0
	for key := range c.State().Objects("workload/task/shop/web/") {
		instance := strings.TrimPrefix(key, "workload/task/shop/web/")
		service, _, replica := strings.Cut(instance, "/")
		if service == "migrate" {
			continue
		}
		if instance = ""; replica {
			instance = key
		}
		if p.restartOne(fmt.Sprintf("%s-%d", id, done), service, instance) {
			done++
		}
	}
	t.Log("restarted", done, "containers", id)
	if done == 0 {
		t.Fatal("no container to restart")
	}
}

// restartOne restarts one container, or says false when no restart of it can
// be planned now.
func (p *prod) restartOne(id, service, instance string) bool {
	t, c := p.t, p.c
	t.Helper()
	client, session := c.AdminSession()
	selection := containerops.Selection{App: "web", Service: service, Instance: instance}
	planned, err := client.PlanTaskRestart(p.ctx, c.Peer(0), session, "shop", control.TaskRestartQuery{Selection: selection})
	if err != nil {
		t.Log("not restarted", service, instance, err)
		return false
	}
	change := control.TaskRestartChange{Tenant: "shop", App: "web", Operation: id, Target: planned.Plan.Target}
	change.Selection.Service, change.Selection.Instance = service, instance
	if code, err := c.Try(0, id, "restart-task", planned.Plan.InventoryRevision, change); err != nil || code != state.Applied {
		t.Fatal("restart", code, err)
	}
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		status, err := client.TaskRestartStatus(p.ctx, c.Peer(0), session, "shop", control.TaskRestartQuery{Selection: containerops.Selection{App: "web"}, Operation: id})
		if err == nil && status.Status == "completed" {
			return true
		}
		if time.Now().After(end) {
			p.report()
			t.Fatal("restart did not end", status.Status, status.Waiting, err)
		}
	}
}

// secretProd is a cluster whose app, deployed once, reads a Vault secret, and
// whose next deploy stays with one new container that never answers.
func secretProd(t *testing.T, edits ...func(*prod)) (*prod, shape) {
	t.Helper()
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	for _, edit := range edits {
		edit(p)
	}
	version := shape{Image: "a"}
	if got := p.deploy("first", version, deployLimit); got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
	return p, version
}

func (p *prod) stall(id, image string, version shape) {
	p.t.Helper()
	version.Image, version.Stuck = image, "rt-gateway"
	if got := p.deploy(id, version, 90*time.Second); got != id+" Applying" {
		p.report()
		p.t.Fatal(got)
	}
}

// takeOver deploys the corrected file and holds it to the end of a takeover:
// it succeeds, no address answers anything but 200 while it runs, and no
// private input stays that no container reads.
func (p *prod) takeOver(version shape) {
	t := p.t
	t.Helper()
	before := len(p.inputs())
	stop := p.watch()
	version.Image = "d"
	got := p.deploy("fix", version, deployLimit)
	stop()
	if got != "fix Succeeded" {
		p.report()
		t.Fatal(got)
	}
	for k, v := range p.bad {
		t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
	p.answersAll("end")
	if got := p.inputs(); len(got) != before {
		t.Error("private inputs left", got)
	}
	// Every container still reads its secret when it starts again.
	p.restart("after")
	p.answersAll("after a restart")
	if t.Failed() {
		p.report()
	}
}

// TestTakeoverWithSecrets takes a deploy over whose first server runs one new
// container that answers and one that never does, in an app whose services
// read a Vault secret.
func TestTakeoverWithSecrets(t *testing.T) {
	p, version := secretProd(t)
	p.stall("stuck", "b", version)
	p.takeOver(version)
}

func TestTakeoverWithSecretsAfterARestart(t *testing.T) {
	p, version := secretProd(t)
	p.stall("stuck", "b", version)
	p.restart("between")
	p.takeOver(version)
}

func TestTakeoverWithSecretsTwice(t *testing.T) {
	p, version := secretProd(t)
	p.stall("stuck", "b", version)
	p.stall("stuck-again", "c", version)
	p.takeOver(version)
}

// TestDownDuringATakeoverOfSecrets removes the app while its corrected file
// takes the stalled deploy over.
func TestDownDuringATakeoverOfSecrets(t *testing.T) {
	p, version := secretProd(t)
	p.stall("stuck", "b", version)
	p.stall("fix", "d", version)
	p.down("down")
}

// TestRestartOfSecrets restarts the containers of the same app with no
// takeover before it.
func TestRestartOfSecrets(t *testing.T) {
	p, _ := secretProd(t)
	p.restart("plain")
	p.answersAll("after a restart")
}

// withoutTakeoverInputs makes the leader (the test process) plan and accept
// entries as a build before app-takeover-inputs, until the returned call. Call
// it on a running cluster: the transport keeps the features it started with.
func withoutTakeoverInputs(t *testing.T) (roll func()) {
	t.Helper()
	full := buildinfo.Own
	var keep []buildinfo.Feature
	for _, f := range full.List() {
		if f != buildinfo.AppTakeoverInputsV1 {
			keep = append(keep, f)
		}
	}
	old, ok := buildinfo.NewFeatures(keep...)
	if !ok {
		t.Fatal("features without app-takeover-inputs")
	}
	buildinfo.Own = old
	roll = func() { buildinfo.Own = full }
	t.Cleanup(roll)
	return roll
}

// TestTakeoverOfADeployStuckBeforeTheRoll takes over, with the first entry
// that names app-takeover-inputs, a deploy stuck before any entry did.
func TestTakeoverOfADeployStuckBeforeTheRoll(t *testing.T) {
	var roll func()
	p, version := secretProd(t, func(*prod) { roll = withoutTakeoverInputs(t) })
	p.stall("stuck", "b", version)
	roll()
	p.takeOver(version)
}
