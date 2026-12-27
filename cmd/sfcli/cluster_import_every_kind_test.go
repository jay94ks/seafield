// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// releaseKinds are the kinds the 0.1.2.x export writes, in its order.
var releaseKinds = []string{"nodes", "tenants", "quotas", "storage", "networks", "network-dns", "domains", "dns-records", "certs", "users", "user-credentials", "volumes", "group", "secrets", "registries", "egress", "dns-upstreams", "cluster-firewall", "backup-stores", "diagnostics-read", "image-merge", "node-shell", "checker-policies", "image-build-policies", "image-build-contexts", "apps", "access-settings", "virtual-apps", "vpn-addresses"}

// testdata/bundle-every-kind is an export of a 0.1.2.x cluster that holds at
// least one item of every kind, sealed to a throwaway cluster's keys. Its
// writer is tests/clusterfixture (SFC_CUTOVER_KEEP). This build has the same
// kinds, reads that bundle, plans every item of it and has a way to adopt
// each kind.
func TestImportTakesEveryKindTheReleaseExports(t *testing.T) {
	decodeEveryItem(t)
	if !slices.Equal(exportbundle.Kinds, releaseKinds) {
		for _, k := range releaseKinds {
			if !slices.Contains(exportbundle.Kinds, k) {
				t.Errorf("no kind %s", k)
			}
		}
		t.Fatalf("kinds differ: %q", exportbundle.Kinds)
	}
	b, _, err := exportbundle.Read("testdata/bundle-every-kind")
	if err != nil {
		t.Fatal(err)
	}

	items := map[string]int{}
	for _, it := range b.Items {
		items[it.Kind]++
	}
	steps, err := exportbundle.Plan(context.Background(), fakeAdopted{}, b)
	if err != nil {
		t.Fatal(err)
	}
	planned := map[string]int{}
	for _, s := range steps {
		planned[s.Kind]++
	}
	for _, kind := range releaseKinds {
		if items[kind] == 0 || planned[kind] != items[kind] {
			t.Errorf("%s: %d item(s), %d planned", kind, items[kind], planned[kind])
		}
		// Certificates, credentials and registries choose their request
		// by the item; the rest have an action by kind.
		if _, ok := adoptActions[kind]; !ok && kind != "certs" && kind != "user-credentials" && kind != "registries" {
			t.Errorf("%s: no way to adopt it", kind)
		}
	}
}

// decodeEveryItem reads each item's data into the type its adopt command
// decodes it into, refusing a field the type does not have.
func decodeEveryItem(t *testing.T) {
	t.Helper()
	var items []exportbundle.Item
	for _, kind := range releaseKinds {
		raw, err := os.ReadFile(filepath.Join("testdata/bundle-every-kind", kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var of []exportbundle.Item
		if err = json.Unmarshal(raw, &of); err != nil {
			t.Fatal(kind, err)
		}
		items = append(items, of...)
	}
	types := map[string]func(oldID string) any{
		"nodes":       func(string) any { return new(control.NodeAdoptionData) },
		"tenants":     func(string) any { return new(access.TenantAdoption) },
		"storage":     func(string) any { return new(control.StorageAdoption) },
		"networks":    func(string) any { return new(control.NetworkAdoption) },
		"network-dns": func(string) any { return new(control.NetworkDNSAdoption) },
		"domains":     func(string) any { return new(tree.Op) },
		"certs":       func(string) any { return new(certstore.AdoptData) },
		"users":       func(string) any { return new(access.UserAdoption) },
		"volumes":     func(string) any { return new(control.VolumeAdoptionData) },
		"group":       func(string) any { return new(control.VaultAdoption) },
		"secrets":     func(string) any { return new(control.VaultAdoption) },
		"registries": func(oldID string) any {
			if strings.HasPrefix(oldID, "external/") {
				return new(control.ExternalRegistryAdoptionData)
			}
			return new(control.RegistryAdoptionData)
		},
		"apps":                 func(string) any { return new(control.AppAdoptionData) },
		"virtual-apps":         func(string) any { return new(control.VirtualAppPut) },
		"vpn-addresses":        func(string) any { return new(control.VPNAddressAdoption) },
		"quotas":               func(string) any { return new(control.QuotaAdoption) },
		"dns-records":          func(string) any { return new(control.DNSRecordsAdoption) },
		"egress":               func(string) any { return new(control.PolicyAdoption) },
		"dns-upstreams":        func(string) any { return new(control.PolicyAdoption) },
		"cluster-firewall":     func(string) any { return new(control.FirewallAdoption) },
		"checker-policies":     func(string) any { return new(control.CheckerPolicyAdoption) },
		"image-build-policies": func(string) any { return new(control.BuildPolicyAdoption) },
		"image-build-contexts": func(string) any { return new(control.BuildContextAdoption) },
		"access-settings":      func(string) any { return new(control.AccessSettingAdoption) },
		"backup-stores":        func(string) any { return new(control.BackupStoreAdoption) },
		"diagnostics-read":     func(string) any { return new(control.DiagnosticsReadAdoption) },
		"image-merge":          func(string) any { return new(control.ImageMergeAdoption) },
		"node-shell":           func(string) any { return new(control.NodeShellAdoption) },
	}
	for _, it := range items {
		// A certificate and a secret are compared by their content tag, not
		// by their sealed box.
		if (it.Kind == "certs" || it.Kind == "secrets") && len(it.Boxes) > 0 && len(it.Tag) == 0 {
			t.Errorf("%s %s: a sealed item without a content tag", it.Kind, it.OldID)
		}
		make, ok := types[it.Kind]
		if !ok {
			// A credential is its sealed box only.
			if it.Kind != "user-credentials" {
				t.Errorf("%s %s: no type to read its data into", it.Kind, it.OldID)
			}
			continue
		}
		d := json.NewDecoder(bytes.NewReader(it.Data))
		d.DisallowUnknownFields()
		if err := d.Decode(make(it.OldID)); err != nil {
			t.Errorf("%s %s: %v", it.Kind, it.OldID, err)
		}
	}
}
