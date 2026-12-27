// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
)

func TestSupportedAndMissingPartitionTheKinds(t *testing.T) {
	got := append(Supported(), Missing()...)
	slices.Sort(got)
	want := slices.Clone(exportbundle.Kinds)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("supported+missing = %v, want every kind once: %v", got, want)
	}
	if got := slices.Sorted(slices.Values(Supported())); !slices.Equal(got, []string{"access-settings", "apps", "backup-stores", "certs", "checker-policies", "cluster-firewall", "diagnostics-read", "dns-records", "dns-upstreams", "domains", "egress", "group", "image-build-contexts", "image-build-policies", "image-merge", "network-dns", "networks", "node-shell", "nodes", "quotas", "registries", "secrets", "storage", "tenants", "user-credentials", "users", "virtual-apps", "volumes", "vpn-addresses"}) {
		t.Fatalf("supported = %v", Supported())
	}
}

func TestMissingKindFailsLoudly(t *testing.T) {
	s := New(Snapshot{})
	for _, k := range Missing() {
		if _, err := s.List(context.Background(), k); !errors.Is(err, ErrKindNotExportable) {
			t.Fatalf("%s: err = %v, want ErrKindNotExportable", k, err)
		}
		if _, err := s.IDs(context.Background(), k); !errors.Is(err, ErrKindNotExportable) {
			t.Fatalf("%s IDs: err = %v", k, err)
		}
	}
}

func TestCancelledContextReadsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(Snapshot{}).List(ctx, "networks"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestTakenReportsTheSnapshotMoment(t *testing.T) {
	_, at, err := New(Snapshot{At: 1234}).Taken(context.Background())
	if err != nil || at != 1234 {
		t.Fatalf("at=%d err=%v", at, err)
	}
}

// A policy scope of a tenant that no longer exists is not exported: the new
// cluster has no such tenant and would refuse the item.
func TestScopeLiveDropsOnlyTenantScopesOfGoneTenants(t *testing.T) {
	live := map[string]bool{"shop": true}
	for scope, want := range map[string]bool{"cluster": true, "tenant/shop": true, "tenant/gone": false, "clusterapp/web": true} {
		if scopeLive(live, scope) != want {
			t.Fatalf("%s: want %v", scope, want)
		}
	}
}
