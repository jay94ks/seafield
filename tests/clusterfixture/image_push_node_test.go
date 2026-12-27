// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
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

// A push that enters at one server reaches a registry on the other one.
func TestImagePushToARegistryOnTheOtherNode(t *testing.T) {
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
	var builders []imagebuild.NodeRoot
	for _, n := range c.Nodes {
		disk := t.TempDir()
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
	var pusher *userauth.RegistryPushClient
	c.Wait("a push reaches the registry", func() bool {
		client, session := c.AdminSession()
		opened, err := client.OpenRegistryPush(ctx, c.Peer(leader), session, userauth.RegistryPushTarget{Tenant: "shop", Registry: "r1", Repository: "shop/web"})
		if err == nil {
			if _, err = opened.Have(digestOf(nil)); err != nil {
				opened.Close()
			}
		}
		if err != nil {
			t.Log(err)
			time.Sleep(time.Second)
			return false
		}
		pusher = opened
		return true
	})
	defer pusher.Close()

	// One layer in a single request, one larger than a resumable step, the
	// configuration and the manifest that names them.
	blob := func(size int) (string, []byte) {
		raw := make([]byte, size)
		_, _ = rand.Read(raw)
		return digestOf(raw), raw
	}
	small, smallRaw := blob(1 << 20)
	if err := pusher.PutBlob(small, int64(len(smallRaw)), bytes.NewReader(smallRaw)); err != nil {
		t.Fatal("blob:", err)
	}
	large, largeRaw := blob(40 << 20)
	id, offset, err := pusher.OpenUpload(large, int64(len(largeRaw)), "")
	if err == nil {
		err = pusher.FinishUpload(id, large, offset, int64(len(largeRaw)), bytes.NewReader(largeRaw[offset:]))
	}
	if err != nil {
		t.Fatal("resumable blob:", err)
	}
	configRaw := []byte(`{"architecture":"amd64","os":"linux","config":{},"rootfs":{"type":"layers","diff_ids":["` + small + `","` + large + `"]}}`)
	config := digestOf(configRaw)
	if err := pusher.PutBlob(config, int64(len(configRaw)), bytes.NewReader(configRaw)); err != nil {
		t.Fatal("config:", err)
	}
	manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d},{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		config, len(configRaw), small, len(smallRaw), large, len(largeRaw))
	stored, err := pusher.PutManifest("v1", "application/vnd.oci.image.manifest.v1+json", []byte(manifest))
	if err != nil || stored != digestOf([]byte(manifest)) {
		t.Fatal("manifest:", stored, err)
	}
	if held, err := pusher.Have(large); err != nil || !held {
		t.Fatal("the registry does not hold the layer:", err)
	}
	pusher.Close()

	// The tenant that used all of this is then deleted to the end. Its build
	// policy holds it until deleted, which works after the registry is gone.
	c.Change(leader, "policy", "set-image-build-policy", 0, control.ImageBuildPolicyPut{Spec: imagebuild.Policy{Schema: 1, Tenant: "shop", Nodes: builders[follower : follower+1], Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 128 << 20, WorkspaceBytes: 1 << 30, CacheBytes: 1 << 30, Registry: "r1", Platforms: []string{"linux/amd64"}, BuilderImage: "registry.example/moby/buildkit@sha256:" + strings.Repeat("a", 64), Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 7}}})
	held := func() string {
		status, err := admin.TenantRetirement(ctx, c.Peer(leader), adminSession, "shop", "")
		if err != nil {
			t.Fatal("tenant status:", err)
		}
		var kinds []string
		for _, r := range status.Remaining {
			kinds = append(kinds, r.Kind)
		}
		return strings.Join(kinds, " ")
	}
	if got := held(); !strings.Contains(got, control.RetirementBuildPolicy) || !strings.Contains(got, "registry") || !strings.Contains(got, "volume") {
		t.Fatal("tenant status does not name what is left:", got)
	}
	selection := control.TenantRetirementSelection{Tenant: "shop", Operation: "retire-shop"}
	if code, err := c.Try(leader, "too-early", "begin-tenant-retirement", revision(), selection); err == nil && code == state.Applied {
		t.Fatal("a build policy did not hold the tenant")
	}
	retry := func(label, action string, expected func() uint64, payload any) {
		n := 0
		c.Wait(label, func() bool {
			n++
			code, err := c.Try(leader, fmt.Sprint(label, n), action, expected(), payload)
			if err != nil || code != state.Applied {
				t.Log(label, code, err)
				time.Sleep(time.Second)
				return false
			}
			return true
		})
	}
	registryRevision := func() uint64 {
		all, err := c.Policy.Registries(c.State())
		if err != nil {
			t.Fatal(err)
		}
		entry, _ := all.Entry("shop", "r1")
		return entry.Revision
	}
	which := control.RegistrySelection{Tenant: "shop", ID: "r1"}
	retry("stop-registry", "stop-registry", registryRevision, which)
	retry("delete-registry", "delete-registry", registryRevision, which)
	retry("unregister-volume", "unregister-fixed-volume", func() uint64 {
		all, err := c.Policy.Volumes(c.State())
		if err != nil {
			t.Fatal(err)
		}
		volume, _ := all.Volume(scope)
		return volume.Revision()
	}, scope)
	retry("delete-policy", "delete-image-build-policy", func() uint64 { return 1 }, control.ImageBuildSelection{Tenant: "shop"})
	retry("retire-begin", "begin-tenant-retirement", revision, selection)
	c.Wait("nodes report the tenant closed", func() bool {
		status, err := admin.TenantRetirement(ctx, c.Peer(leader), adminSession, "shop", "")
		done := err == nil && status.RemainingCount == 0 && status.ClosedOwners == status.OwnerCount
		if !done {
			t.Log(status.RemainingCount, status.ClosedOwners, status.OwnerCount, status.Remaining, err)
			time.Sleep(2 * time.Second)
		}
		return done
	})
	retry("retire-finish", "finish-tenant-retirement", revision, selection)
}

func digestOf(raw []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)) }
