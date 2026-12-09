// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/userauth"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func TestLifecycleEditorActualUnixEntryRelaysOriginalSourceToInstalledProvider(t *testing.T) {
	testRealManagedJoin(t, false, "lifecycle-editor")
}

// Same managed join/Raft/SFCP and actual source DBs, without Docker or a compiler.
func verifyLifecycleEditorRemoteProvider(t *testing.T, ctx context.Context, entry, provider *Runtime, c userauth.Client, peer sfcp.Peer, session access.Session, policy control.Policy, submit func(string, string, uint64, any), wait func(string, func() bool), root string) {
	t.Helper()
	submit("editor-tenant", "create-tenant", 0, control.TenantID{ID: "editor"})
	view, err := entry.Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	users, err := policy.Catalog(view.State)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := users.Tenant("editor")
	submit("editor-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("editor", tenant.AllowedNodes, []string{"node-a", "node-b"}))
	p := checker.TenantPolicy{Tenant: "editor", Enabled: true, Execution: checker.ExecutionPolicy{MaxConcurrent: 1, TimeoutMS: 5000, MemoryBytes: 32 << 20, OutputBytes: 4096, ProbeBytes: 4096, Capabilities: []string{"file"}}, SourceBytes: checker.MaxScriptBytes}
	submit("editor-policy", "set-lifecycle-policy", 0, p)
	data := []byte(`throw new Error("source editing must not execute top-level code");
export default async function check(req, probe) {
  return { status: "pass" };
}
` + strings.Repeat("// original remote UTF-8 원본\n", 2000))
	// The provider answers a relayed stage from its own committed view; the
	// entry checked the tenant and policy on the leader's. Wait until the
	// provider holds what the leader committed, or it refuses the relay.
	committed, err := entry.Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	wait("provider holds the editor policy", func() bool {
		v, err := provider.Engine().Read(ctx, false)
		return err == nil && v.RaftIndex >= committed.RaftIndex
	})
	d := checker.SourceDescriptor{Tenant: "editor", SDK: 1, Digest: sha256.Sum256(data), Length: uint64(len(data))}
	upload := sha256.Sum256([]byte("original remote editor upload"))
	localPeer := peer
	localPeer.Endpoint = "unix://" + filepath.Join(root, "editor-entry.sock")
	if err = entry.Mesh.ListenUnix(strings.TrimPrefix(localPeer.Endpoint, "unix://")); err != nil {
		t.Fatal(err)
	}
	local := c
	local.Mesh, err = sfcp.NewTransport(c.Self, c.Cluster, func(k sfcp.Identity) (sfcp.Peer, bool) { return localPeer, k == localPeer.Key })
	if err != nil {
		t.Fatal(err)
	}
	defer local.Mesh.Close()
	local.Peers = []sfcp.Peer{localPeer}
	staged, err := local.StageLifecycleSource(ctx, localPeer, session, "node-b", d, upload, data)
	if err != nil || !staged.Valid() || staged.Source == nil || staged.Owner != provider.Identity.Public || staged.Node != "node-b" {
		t.Fatal("Unix entry to checked remote source provider", staged, err)
	}
	if _, _, err = entry.checkers.sources.SourceArtifact(ctx, d); !errors.Is(err, storage.ErrMissing) {
		t.Fatal("entry duplicated remote provider source", err)
	}
	_, actual, err := provider.checkers.sources.SourceArtifact(ctx, d)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("provider actual cache bytes", err)
	}
	clear(actual)
	submit("editor-register", "put-lifecycle-script", 0, control.LifecycleScriptPut{Tenant: "editor", Name: "remote", Source: *staged.Source})
	for _, endpoint := range []struct {
		client userauth.Client
		peer   sfcp.Peer
	}{{c, peer}, {local, localPeer}} {
		text, err := endpoint.client.LifecycleSource(ctx, endpoint.peer, session, "editor", "remote", 1)
		if err != nil || text.Source != string(data) || text.Digest != d.Digest {
			t.Fatal("entry reads exact remote registered source", endpoint.peer.Endpoint, err)
		}
	}
	recovered, err := c.RecoverLifecycleSource(ctx, peer, session, "node-b", d, upload)
	if err != nil || recovered.Source == nil || !bytes.Equal(recovered.Source.Signature, staged.Source.Signature) {
		t.Fatal("remote original upload recovery", err)
	}
	t.Log("actual Unix User entry -> authenticated installed non-voter provider: JavaScript syntax check without running top-level code, owner-only source DB, registered original pages via Unix/QUIC member read permits and same upload recovery; no compiler/Docker/health claim")
}
