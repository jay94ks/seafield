// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A registry created again under a deleted name on the same volume serves
// from a data directory of its own.
func TestRegistryCreatedAgainOnItsVolume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := New(t, ctx, 2)
	leader := -1
	for i, n := range c.Nodes {
		if n.Runtime.Engine().IsLeader() {
			leader = i
		}
	}
	if leader < 0 {
		t.Fatal("no leader")
	}
	follower := (leader + 1) % 2

	c.Change(leader, "tenant", "create-tenant", 0, control.TenantID{ID: "shop"})
	revision := func() uint64 {
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		tenant, _ := catalog.Tenant("shop")
		return tenant.Revision
	}
	ids := []string{c.Nodes[0].ID, c.Nodes[1].ID}
	c.Change(leader, "nodes", "set-nodes", revision(), control.NodeChange{Tenant: "shop", Add: ids})
	c.Change(leader, "trust", "set-trust", revision(), control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: "registry.example", Repository: "**"}}})
	disks := map[string]string{}
	var builders []imagebuild.NodeRoot
	for _, n := range c.Nodes {
		disk := t.TempDir()
		disks[n.ID] = disk
		if err := os.Chmod(disk, 0o755); err != nil {
			t.Fatal(err)
		}
		c.Change(leader, "storage-"+n.ID, "add-node-storage", 0, nodestorage.Definition{Node: n.ID, ID: "data", Path: disk, Tenants: []string{"shop"}})
		var root nodestorage.Root
		c.Wait("storage root of "+n.ID, func() bool {
			roots, err := c.Policy.NodeStorage(c.State())
			if err != nil {
				return false
			}
			var ok bool
			root, ok = roots.Root(n.ID, "data")
			return ok
		})
		builders = append(builders, imagebuild.NodeRoot{Node: n.ID, Root: root.Reference(c.ID)})
	}
	applies := func(label, action string, payload any) {
		c.Wait(label, func() bool {
			code, err := c.Try(leader, label+time.Now().Format("150405.000000"), action, 0, payload)
			if err != nil || code != state.Applied {
				time.Sleep(200 * time.Millisecond)
			}
			return err == nil && code == state.Applied
		})
	}
	scope := volumes.Scope{Cluster: c.ID, Tenant: "shop", ID: "reg", Generation: 1}
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	rawDomain, err := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	if err != nil {
		t.Fatal(err)
	}
	c.Change(leader, "domain", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "example.test", Value: rawDomain}}})
	admin, adminSession := c.AdminSession()
	chain, key, _ := selfSigned(t, "reg.example.test")
	receipt, err := admin.WriteCertificate(ctx, c.Peer(leader), adminSession, userauth.CertificateInput{Request: "registry-certificate", Chain: chain, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	c.Change(leader, "registry-certificate", "put-certificate", 0, control.CertificatePut{Certificate: receipt})
	applies("volume", "register-fixed-volume", control.VolumeFixedRegister{Scope: scope, Node: builders[follower].Node, Storage: "data", Path: "reg", RootGeneration: builders[follower].Root.Generation, QuotaMode: "observe"})
	applies("registry", "put-registry", control.RegistryPut{Spec: registry.Specification{Schema: 1, Tenant: "shop", ID: "r1", Node: builders[follower].Node, Volume: scope, Address: "127.0.0.1:5443", Authority: "reg.example.test:5443",
		Metadata: registry.MetadataLimits{ManifestBytes: 4 << 20, Records: 4096, TotalBytes: 64 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 30, TotalBytes: 1 << 30, Records: 16384},
		Budget: workload.Resources{CPU: 1000, Memory: 256 << 20}, MaxRequests: 64, MaxHeaderBytes: 16 << 10, RequestTimeoutMS: 60000, TokenSeconds: 300}})

	c.Change(leader, "start", "start-registry", 1, control.RegistrySelection{Tenant: "shop", ID: "r1"})
	entry := func() control.RegistryEntry {
		book, err := c.Policy.Registries(c.State())
		if err != nil {
			t.Fatal(err)
		}
		e, _ := book.Entry("shop", "r1")
		return e
	}
	serving := func(label string) control.RegistryEntry {
		c.Wait(label, func() bool {
			e := entry()
			return e.Active != nil && e.Active.Ready != nil
		})
		return entry()
	}
	first := serving("the registry serves")
	c.Change(leader, "stop", "stop-registry", first.Revision, control.RegistrySelection{Tenant: "shop", ID: "r1"})
	c.Wait("the registry stopped", func() bool { return entry().Active == nil })
	c.Change(leader, "delete", "delete-registry", entry().Revision, control.RegistrySelection{Tenant: "shop", ID: "r1"})
	deleted := entry()

	// The same name on the same volume.
	spec := deleted.Spec
	spec.Enabled = true
	c.Change(leader, "again", "put-registry", deleted.Revision, control.RegistryPut{Spec: spec})

	again := serving("the registry created again serves")
	if again.Generation <= deleted.Generation || again.Revision <= deleted.Revision {
		t.Fatal("not a later life", again.Generation, again.Revision)
	}
	for _, dir := range []string{"registry", "registry-" + strconv.FormatUint(deleted.Revision, 10)} {
		if _, err := os.Stat(filepath.Join(disks[spec.Node], "tenants", "shop", "reg", dir, "registry.db")); err != nil {
			t.Fatal("registry data directory", dir, err)
		}
	}
}
