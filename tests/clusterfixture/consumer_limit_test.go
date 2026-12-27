// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// Two apps on one network need more connections than the server's limit
// allows: the second one waits, app status names the limit, and raising it
// lets the deploy finish.
func TestAppsSharingANetworkOverTheConsumersLimitSayWhy(t *testing.T) {
	x := stopFirstGateway(t)
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	service := func(name string) string {
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + x.c.Nodes[0].ID + "}\n"
	}
	accept := func(app, id, services string) {
		doc := "name: " + app + "\nservices:\n" + services + "networks:\n  app: {external: true, name: lan}\n"
		artifact := x.c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
		x.c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: app, Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			x.c.Change(0, fmt.Sprintf("%s-part-%d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: app, Deployment: "prod", Upload: id, Operation: id}
		try := 0
		x.c.Wait("deploy "+id+" accepted", func() bool {
			apps, err := x.c.Policy.Apps(x.state())
			if err != nil {
				t.Fatal(err)
			}
			expected := uint64(0)
			target := control.AppCreateTarget(x.c.ID, "shop", app, "prod")
			begin.Target = &target
			for _, record := range apps.Records() {
				if record.App == app {
					expected, begin.Target = record.Revision, record.BeginTarget
				}
			}
			try++
			code, err := x.c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
			return err == nil && code == state.Applied
		})
	}
	// limit sets the connections scope may make on the first server.
	limit := func(id, scope string, consumers int) {
		resources, err := x.c.Policy.Resources(x.state())
		if err != nil {
			t.Fatal(err)
		}
		l, _ := resources.Quotas.Limit(scope, x.c.Nodes[0].ID)
		revision := l.Revision
		l.Revision, l.Owner, l.MaxConsumers = 0, [32]byte{}, consumers
		x.c.Change(0, id, "set-node-quota", revision, l)
	}
	succeeded := func(app, op string) {
		x.c.Wait(app+" "+op+" succeeded", func() bool {
			apps, err := x.c.Policy.Apps(x.state())
			if err != nil {
				t.Fatal(err)
			}
			e, found := apps.Execution("shop", app)
			return found && e.ActiveOperation() == op && e.Status() == "Succeeded"
		})
	}
	why := func(app, op string) string {
		client, session := x.c.AdminSession()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		reply, err := client.AppOperation(ctx, x.c.Peer(0), session, "shop", control.AppOperationRequest{App: app, ID: op})
		if err != nil {
			return ""
		}
		return strings.Join(reply.Operation.Waiting, "\n")
	}
	limit("tenant-low", "shop", 8)
	limit("node-low", "", 8)
	accept("one", "one-1", service("a"))
	succeeded("one", "one-1")
	accept("two", "two-1", service("c"))
	x.c.Wait("the wait names the limit", func() bool { return strings.Contains(why("two", "two-1"), "limit 8 (CONSUMER_NODE_LIMIT)") })
	limit("node-high", "", 65536)
	limit("tenant-high", "shop", 65536)
	succeeded("two", "two-1")
}
