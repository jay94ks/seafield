// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/live"
)

// The node that takes a user's app operation files its live receipt under the
// pair the app record now names.
func TestAppOperationFilesAReceipt(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := NewIDs(t, ctx, ServerIDs(2))
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{ServerID(0)}))

	data, err := json.Marshal(control.AppAdoptionData{Tenant: "shop", App: "kept",
		Document: "name: kept\nservices:\n  web:\n    image: docker.io/library/nginx@sha256:" + strings.Repeat("a", 64) + "\n    mem_limit: 16m\n    x-sfc: {node: " + ServerID(0) + "}\n"})
	if err != nil {
		t.Fatal(err)
	}
	item := exportbundle.Adoption{Kind: "apps", OldID: "shop/kept", OldRevision: 1, BundleID: "bundle-1", Data: data}
	item.Digest = exportbundle.AdoptionDigest(item)
	c.Change(0, "upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "kept", Deployment: "kept", ID: "item", Length: len(data), Digest: sha256.Sum256(data)})
	c.Change(0, "part", "put-app-part", 1, control.AppUploadPart{Tenant: "shop", ID: "item", Data: data})
	item.Data = nil
	c.Change(0, "adopt", control.AdoptAppAction, 0, control.AppAdopt{Tenant: "shop", App: "kept", Operation: "adopt-item", Upload: "item", Adoption: item})

	apps, err := c.Policy.Apps(c.State())
	if err != nil {
		t.Fatal(err)
	}
	mark, ok := apps.OpOf("shop", "kept")
	if !ok {
		t.Fatal("no action on the record")
	}
	c.Wait("the receipt of the adoption", func() bool {
		for _, n := range c.Nodes {
			if _, evidence := n.Runtime.Receipts().Lookup(control.AppRecordKey("shop", "kept"), mark.ID.String(), mark.Revision); evidence == live.Executed {
				return true
			}
		}
		return false
	})
}
