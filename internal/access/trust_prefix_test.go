// SPDX-License-Identifier: Apache-2.0

package access

import "testing"

// One pattern rule for tenant trust and external sources: an exact
// repository, REGISTRY/** or PREFIX/**, matched by whole path segments,
// the most specific rule winning.
func TestTrustPatternsAndPrefixes(t *testing.T) {
	const r = "reg.vt.lab.test:5443"
	for _, c := range []struct {
		pattern string
		valid   bool
	}{{"**", true}, {"vt/tagt", true}, {"vt/**", true}, {"vt/a/**", true}, {"vt*", false}, {"vt/*", false}, {"**/vt", false}, {"vt/**/x", false}, {"VT/**", false}} {
		if ValidRepositoryPattern(r, c.pattern) != c.valid {
			t.Fatal("pattern", c.pattern)
		}
	}
	prefix := TrustRule{Registry: r, Repository: "vt/**"}
	if _, err := CanonicalTrust([]TrustRule{prefix}); err == nil {
		t.Fatal("the strict rule set took a prefix")
	}
	if _, err := CanonicalTrustRules([]TrustRule{prefix}); err != nil {
		t.Fatal("prefix refused", err)
	}
	if _, err := CanonicalTrustRules([]TrustRule{{Registry: r, Repository: "**/**"}}); err == nil {
		t.Fatal("**/** is not a prefix rule")
	}
	for repo, want := range map[string]bool{"vt/a": true, "vt/a/b": true, "vtx/a": false, "vt": false, "other/vt/a": false} {
		if _, ok := MatchImageTrust([]TrustRule{prefix}, r, repo); ok != want {
			t.Fatal("match", repo)
		}
	}
	exact := TrustRule{Registry: r, Repository: "vt/a"}
	all := TrustRule{Registry: r, Repository: "**"}
	longer := TrustRule{Registry: r, Repository: "vt/a/**"}
	rules := []TrustRule{all, prefix, longer, exact}
	for repo, want := range map[string]TrustRule{"vt/a": exact, "vt/a/b": longer, "vt/b": prefix, "x": all} {
		if got, _ := MatchImageTrust(rules, r, repo); got != want {
			t.Fatal("most specific", repo, got)
		}
	}
}
