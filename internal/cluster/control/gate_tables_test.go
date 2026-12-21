// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/gatetable"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// codeName makes a verdict readable in a table failure.
func codeName(c state.Code) string {
	for name, v := range map[string]state.Code{"Applied": state.Applied, "ConditionFailed": state.ConditionFailed, "Invalid": state.Invalid, "Forbidden": state.Forbidden, "LedgerFull": state.LedgerFull, "RequestConflict": state.RequestConflict} {
		if v == c {
			return name
		}
	}
	return fmt.Sprint(int(c))
}

func gateFeatures(t *testing.T, gate bool, f buildinfo.Feature) buildinfo.Features {
	t.Helper()
	if !gate {
		return buildinfo.Features{}
	}
	out, ok := buildinfo.NewFeatures(f)
	if !ok {
		t.Fatal("feature not accepted")
	}
	return out
}

// Incident #1934 (storage root by disk name): the verdict of a "<disk>:/path"
// root with and without storage-disk-names, and of an absolute root that never
// needed it.
func TestGateTableStorageDiskNames(t *testing.T) {
	root := func(path string) func(*testing.T, bool) string {
		return func(t *testing.T, gate bool) string {
			f := newNodeStorageFixture(t)
			f.features = gateFeatures(t, gate, buildinfo.StorageDiskNamesV1)
			_, r := f.try("admin", "add-node-storage", 0, nodestorage.Definition{Node: "node-a", ID: "hdd", Path: path, Tenants: []string{"tenant"}})
			return codeName(r.Code)
		}
	}
	gatetable.Check(t, []gatetable.Case{
		{Name: "disk-name-root", Off: "ConditionFailed", On: "Applied", Run: root("disk2:/data")},
		{Name: "disk-name-whole-disk", Off: "ConditionFailed", On: "Applied", Run: root("disk2:")},
		gatetable.Same("absolute-root", "Applied", root("/mnt/hdd")),
	})
}

// Incident #1936 (register a volume by a path relative to the tenant's
// folder): the verdict with and without storage-volume-register-paths.
func TestGateTableVolumeRegisterPaths(t *testing.T) {
	register := func(path string) func(*testing.T, bool) string {
		return func(t *testing.T, gate bool) string {
			f, q := fixedRegistrationFixture(t)
			f.features = gateFeatures(t, gate, buildinfo.StorageVolumeRegisterPathsV1)
			q.Path = path
			_, r := f.try("manager", "register-fixed-volume", 0, q)
			return codeName(r.Code)
		}
	}
	gatetable.Check(t, []gatetable.Case{
		{Name: "relative", Off: "Invalid", On: "Applied", Run: register("database")},
		{Name: "relative-escape", Off: "Invalid", On: "Invalid", Run: register("../escape")},
		gatetable.Same("absolute", "Applied", register("/mnt/hdd/database")),
	})
}

// Incident #1927 (password link for key-only and password accounts): a new
// request form (self) with and without account-self-password, and the old
// form sent by the user itself (refused as before, with or without it).
func TestGateTableSelfPassword(t *testing.T) {
	issue := func(self bool) func(*testing.T, bool) string {
		return func(t *testing.T, gate bool) string {
			f := newSelfPasswordFixture(t)
			f.noFeature = !gate
			s := f.session("k1")
			r := f.request("pw1", 1)
			if self {
				r = f.proved(r)
			}
			return codeName(f.tryUser(s, "issue", "issue-initial-credential", r.ExpectedUserRevision, f.fact(r, false)).Code)
		}
	}
	gatetable.Check(t, []gatetable.Case{
		{Name: "self-password", Off: "Invalid", On: "Applied", Run: issue(true)},
		gatetable.Same("old-form-by-the-user-itself", "Forbidden", issue(false)),
	})
}

// Every rule of the feature table names one action once and a feature the
// build table knows by name; the table is what the entry's features come from.
func TestFeatureRulesAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range featureRules {
		if r.action == "" || seen[r.action] {
			t.Fatal("a rule with no action, or two rules for one action:", r.action)
		}
		seen[r.action] = true
		if r.feature.String() == "" || !r.feature.Stable() {
			t.Fatal("rule names an unnamed or unstable feature:", r.action)
		}
		op := UserOperation{Change: Change{Action: r.action}}
		if r.uses == nil {
			if f, err := changeFeatures(op); err != nil || !f.Has(r.feature) {
				t.Fatal("an unconditional rule did not name its feature:", r.action, err)
			}
		}
	}
	if len(featureRules) != 6 {
		t.Fatal("a rule was added or removed without a test for its payload: ", len(featureRules))
	}
}
