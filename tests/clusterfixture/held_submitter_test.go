// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// Another user's deploy is held for a tag and its submitter is disabled: it
// ends as failed, the app goes on under the acceptance it had before, keeps
// answering, takes a new deploy and can be taken down.
func TestHeldDeployOfADisabledSubmitterEnds(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	registry := tagRegistry(t)
	x := stopFirstGateway(t)
	catalog, err := x.c.Policy.Catalog(x.state())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	x.c.Change(0, "trust-test-registry", "set-trust", tenant.Revision, control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: registry.host, Repository: "**"}}})
	digest := registry.push("prod", "first")
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	x.c.Nodes[0].Engine.Publish(cfg, digest)
	// document is the web app, with a second service of the same tag when extra.
	document := func(mode string, extra bool) string {
		service := func(name string) string {
			return "  " + name + ":\n    image: " + registry.host + "/web:prod\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + mode + "}\n    networks: {app: {}}\n    x-sfc: {node: " + x.c.Nodes[0].ID + ", ready: {http: /readyz, port: 8080}}\n"
		}
		services := service("web") + "    volumes: [data:/data]\n"
		if extra {
			services += service("extra")
		}
		return "name: web\nx-sfc:\n  ingress:\n  - node: " + x.c.Nodes[1].ID + "\n    host: web.example\n    service: web\n    port: 8080\n    health: /readyz\nservices:\n" + services + "networks:\n  app: {external: true, name: lan}\nvolumes:\n  data: {x-sfc: {uid: 10001, gid: 10001, mode: \"0750\"}}\n"
	}
	gatewayAccept(t, x.c, "one", document("one", false))
	x.replaced("one")
	x.forget()

	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dev := access.User{ID: "u-dev", Username: "dev", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte(public), Enabled: true}}}
	x.c.Change(0, "add-dev", "put-user", 0, dev)
	session, err := x.c.client.Login(x.c.ctx, x.c.Peer(0), "dev", private)
	if err != nil {
		t.Fatal(err)
	}
	// apply sends one change as dev, under a new request ID until it is taken.
	apply := func(id, action string, expected func() (uint64, any)) {
		try := 0
		x.c.Wait(id, func() bool {
			try++
			revision, payload := expected()
			raw, err := control.ChangeBytes(action, "u-dev", revision, payload)
			if err != nil {
				t.Fatal(err)
			}
			var change control.Change
			if err = json.Unmarshal(raw, &change); err != nil {
				t.Fatal(err)
			}
			op, err := x.c.client.Prepare(x.c.ctx, x.c.Peer(0), session, fmt.Sprintf("%s-%d", id, try), change)
			if err != nil {
				return false
			}
			reply, err := x.c.client.Operation(x.c.ctx, x.c.Peer(0), op, false)
			return err == nil && reply.Result != nil && reply.Result.Code == state.Applied
		})
	}

	original := x.containers()
	registry.stall.Store(true)
	artifact, err := x.c.client.StreamAppPlan(x.c.ctx, x.c.Peer(0), session, "shop", control.AppPlanRequest{Document: []byte(document("one", true)), Deployment: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	apply("two-upload", "begin-app-upload", func() (uint64, any) {
		return 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: "two", Length: len(artifact), Digest: sha256.Sum256(artifact)}
	})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		apply(fmt.Sprintf("two-part-%d", i), "put-app-part", func() (uint64, any) {
			return uint64(i + 1), control.AppUploadPart{Tenant: "shop", ID: "two", Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]}
		})
	}
	apply("two-begin", "begin-app", func() (uint64, any) {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		record := apps.Records()[0]
		return record.Revision, control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: "two", Operation: "two", Target: record.BeginTarget}
	})
	execution := func() deployment.Execution {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		return e
	}
	if e := execution(); !e.TagHeld() {
		t.Fatal("not held", e.ActiveOperation(), e.Status())
	}
	catalog, err = x.c.Policy.Catalog(x.state())
	if err != nil {
		t.Fatal(err)
	}
	user, _ := catalog.User("u-dev")
	x.c.Change(0, "disable-dev", "put-user", user.Revision, access.User{ID: "u-dev", Username: "dev", SystemAdmin: true})
	// The row with what the deploy replaced reads back from a snapshot.
	encoded, err := state.Encode(x.state())
	if err != nil {
		t.Fatal(err)
	}
	restored, err := state.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.c.Policy.Apps(restored); err != nil {
		t.Fatal(err)
	}
	// deleteDev tries to delete the account.
	deleteDev := func(id string) state.Code {
		catalog, err := x.c.Policy.Catalog(x.state())
		if err != nil {
			t.Fatal(err)
		}
		user, _ := catalog.User("u-dev")
		code, err := x.c.Try(0, id, control.DeleteUserAction, user.Revision, access.UserDelete{User: "u-dev"})
		if err != nil {
			t.Log(id, err)
		}
		return code
	}
	// The held deploy is the app's acceptance, so its account stays.
	if code := deleteDev("delete-held"); code == state.Applied {
		t.Fatal("the account of a held deploy was deleted")
	}
	registry.stall.Store(false)
	x.c.Wait("the held deploy ends", func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		inventory, _ := apps.Inventory("shop", "web")
		ended, found := inventory.Operation("two")
		e := execution()
		return found && ended.Failed && ended.Reason == "PLAN_INPUTS_UNAVAILABLE" && e.ActiveOperation() == "one" && e.Status() == "Succeeded"
	})
	x.unbroken()
	// Nothing of the app names the account any more.
	if code := deleteDev("delete-after"); code != state.Applied {
		t.Fatal("delete after the end", code)
	}
	if now := x.containers(); len(now) != 1 || now[0] != original[0] {
		t.Fatal("the containers changed", original, now)
	}
	gatewayAccept(t, x.c, "three", document("three", false))
	x.replaced("three")
	try := 0
	x.c.Wait("down accepted", func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		record := apps.Records()[0]
		try++
		code, err := x.c.Try(0, fmt.Sprintf("down-%d", try), "down-app", record.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: record.DownTarget})
		return err == nil && code == state.Applied
	})
	x.c.Wait("the app is down", func() bool { return len(x.containers()) == 0 })
}
