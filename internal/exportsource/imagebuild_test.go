// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func TestBuildPoliciesNameNodesAndRootsNotKeys(t *testing.T) {
	root := nodestorage.Reference{Cluster: [32]byte{1}, Node: "n-1", Key: [32]byte{2}, ID: "data1", Generation: 7, Path: "/srv"}
	recs, err := BuildPolicies([]imagebuild.Policy{
		{Tenant: "shop", Nodes: []imagebuild.NodeRoot{{Node: "n-1", Root: root}}, Concurrency: 2, Registry: "main"},
		{Tenant: "gone", Concurrency: 1},
	}, map[string]uint64{"shop": 4}, map[string]string{"n-1": "jay1"}, map[string]bool{"shop": true})
	if err != nil || len(recs) != 1 || recs[0].OldID != "shop" || recs[0].OldRevision != 4 {
		t.Fatalf("%+v %v", recs, err)
	}
	d := string(recs[0].Data)
	if !strings.Contains(d, `"Nodes":[{"Node":"jay1","Root":"data1"}]`) || strings.Contains(d, "Generation") || strings.Contains(d, "Cluster") {
		t.Fatalf("old keys leaked or nodes unnamed: %s", d)
	}
	if _, err := BuildPolicies([]imagebuild.Policy{{Tenant: "shop", Nodes: []imagebuild.NodeRoot{{Node: "n-9"}}}}, nil, map[string]string{}, map[string]bool{"shop": true}); err == nil || !strings.Contains(err.Error(), "n-9") {
		t.Fatalf("an unknown node must be named in the refusal: %v", err)
	}
}

func TestBuildContextsKeepSecretNamesOnly(t *testing.T) {
	root := nodestorage.Reference{Node: "n-1", ID: "data1", Generation: 3}
	recs, err := BuildContexts([]imagebuild.ContextSpec{
		{Tenant: "shop", ID: "web", Kind: "git", Root: root, Dockerfile: "Dockerfile", Repository: "shop/web", Tags: []string{"latest"}, Platforms: []string{"linux/amd64"},
			Secrets: []imagebuild.SecretMount{{ID: "npm", Secret: "npm-token", Key: "token"}}, Git: &imagebuild.GitContext{Repository: "https://example.com/r.git", Ref: "main", CredentialProfile: "ci"}},
		{Tenant: "gone", ID: "x", Root: root},
	}, nil, map[string]string{"n-1": "jay1"}, map[string]bool{"shop": true})
	if err != nil || len(recs) != 1 || recs[0].OldID != "shop/web" || recs[0].OldRevision != 1 {
		t.Fatalf("%+v %v", recs, err)
	}
	d := string(recs[0].Data)
	if !strings.Contains(d, `"Root":{"Node":"jay1","Root":"data1"}`) || !strings.Contains(d, `"CredentialProfile":"ci"`) || !strings.Contains(d, `"Secret":"npm-token"`) || strings.Contains(d, "Generation") {
		t.Fatalf("%s", d)
	}
}
