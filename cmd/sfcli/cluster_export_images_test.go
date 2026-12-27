// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// Only servers with a recorded store are asked about, with their live
// registries.
func TestGroupByImageStore(t *testing.T) {
	entry := func(node, tenant, id string, deleted bool) control.RegistryEntry {
		e := control.RegistryEntry{Deleted: deleted}
		e.Spec.Node, e.Spec.Tenant, e.Spec.ID = node, tenant, id
		return e
	}
	got := groupByImageStore([]control.RegistryEntry{entry("store", "t", "a", false), entry("store", "", "c", false), entry("store", "t", "gone", true), entry("plain", "t", "b", false)},
		func(node string) bool { return node == "store" })
	if len(got) != 1 || strings.Join(got["store"], ",") != "t/a,c" {
		t.Fatalf("grouped: %v", got)
	}
}

// A server passes only when its store says no registry depends on it and no
// new blob will be moved there.
func TestSharedImageRefusals(t *testing.T) {
	pages := map[string]control.ClusterImagesPage{
		"closed":  {Code: "no-store"},
		"emptied": {Code: "ok", Count: 2, Unreferenced: 2},
		"shared":  {Code: "ok", Count: 3, Unreferenced: 1},
		"merging": {Code: "ok", Merging: true},
	}
	stores := map[string][]string{"closed": {"a"}, "emptied": {"b"}, "shared": {"t/z", "t/c"}, "merging": {"d"}, "away": {"e"}}
	got := sharedImageRefusals(context.Background(), stores, func(_ context.Context, q control.ClusterImagesQuery) (control.ClusterImagesPage, error) {
		p, ok := pages[q.Node]
		if !ok {
			return p, errors.New("unavailable")
		}
		return p, nil
	})
	if len(got) != 4 {
		t.Fatalf("refusals: %q", got)
	}
	for i, want := range [][]string{{"server away", "cannot be read"}, {"server closed", "recorded but not open"}, {"server merging", "merging is on"}, {"server shared", "t/c, t/z", "2 blobs"}} {
		for _, text := range want {
			if !strings.Contains(got[i], text) {
				t.Fatalf("%q lacks %q", got[i], text)
			}
		}
	}
}

// A refusal names a server as the operator knows it, in the commands too.
func TestNameServers(t *testing.T) {
	got := nameServers([]string{"server 0a1b: run 'sfcli node image-merge set 0a1b off'", "server 9f: away"}, map[string]string{"0a1b": "jay2", "9f": ""})
	if got[0] != "server jay2: run 'sfcli node image-merge set jay2 off'" || got[1] != "server 9f: away" {
		t.Fatalf("%q", got)
	}
}
