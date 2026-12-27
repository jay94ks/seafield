// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestOwnListSorted keeps Own one name per line in name order, so two PRs
// that each add a feature touch different lines.
func TestOwnListSorted(t *testing.T) {
	src, err := os.ReadFile("features.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)var Own = mustFeatures\(\n(.*?)\)\n`).FindSubmatch(src)
	if m == nil {
		t.Fatal("Own is not written one name per line")
	}
	var names []string
	for _, line := range strings.Split(strings.TrimRight(string(m[1]), "\n"), "\n") {
		name, ok := strings.CutSuffix(strings.TrimPrefix(line, "\t"), ",")
		if !ok || strings.ContainsAny(name, " ,\t") {
			t.Fatalf("Own line %q is not one name with a trailing comma", line)
		}
		names = append(names, name)
	}
	if !slices.IsSorted(names) {
		t.Fatalf("Own is not in name order: %v", names)
	}
	if len(names) != len(Own.List()) {
		t.Fatalf("Own lists %d names but holds %d features", len(names), len(Own.List()))
	}
}

// TestOwnFitsOlderPeers: a build up to 0.1.2.60 takes a first field of more
// than MaxFirstFeatures as no feature at all. A new feature goes into Late.
func TestOwnFitsOlderPeers(t *testing.T) {
	if n := len(Own.Without(Late).List()); n > MaxFirstFeatures {
		t.Fatalf("Own less Late holds %d features, an older peer reads at most %d: list the new one in Late", n, MaxFirstFeatures)
	}
	if !Own.HasAll(Late) {
		t.Fatalf("Late lists features Own does not have: %s", Late.Without(Own))
	}
}

// TestBaselineIsFixed: the 0.1.0 baseline never grows. A new feature must be
// left out of Baseline, or a mixed-version cluster looks as if every server
// had it.
func TestBaselineIsFixed(t *testing.T) {
	want := []string{
		"network-rotated-closure-v1",
		"network-drained-tunnels-v1",
		"network-leave-dns-v1",
		"network-leave-dns-applied-v1",
		"ingress-tree-v1",
		"certificate-store-v1",
		"account-credential-revisions-v1",
		"account-session-renew-v1",
		"account-compat-credentials-v1",
		"account-compat-federation-v1",
		"account-recovery-cards-v1",
		"account-delete-v1",
		"account-self-password-v1",
		"state-ledger-rotation-v1",
		"image-trust-prefix-v1",
		"app-task-image-digest-v1",
		"app-task-engine-restart-v1",
		"storage-backup-stores-v1",
		"storage-volume-register-paths-v1",
		"storage-storage-disk-names-v1",
		"dns-records-v1",
	}
	var got []string
	for _, f := range Own.List() {
		if Baseline(f) {
			got = append(got, f.String())
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("baseline features are %v, want %v", got, want)
	}
}

// A feature that every server has to have before it is used has to be one
// this build announces.
func TestRouteRequestsIsAnnounced(t *testing.T) {
	for _, f := range []Feature{AppRouteRequestsV1, AppCDCarriedPlanV1, AppIngressDefaultsKeptV1} {
		if !Own.Has(f) || !Late.Has(f) {
			t.Fatal("not announced:", f.String())
		}
	}
}
