// SPDX-License-Identifier: Apache-2.0

package control

import (
	"os"
	"regexp"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// A CD command names no features: what a deploy decides from them, a CD
// planning must set too.
func TestDeliveryVerdictsCoverWhatADeploySets(t *testing.T) {
	// A deploy asks for these, or they are not decisions of a CD plan.
	except := map[string]bool{
		"FeatureReplaceAll": true, "FeatureTakeover": true, "FeatureTagReplan": true,
		"FeatureSurgeDown": true, "FeatureObservationFacts": true,
	}
	set := func(path string, pattern string) map[string]bool {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(body), -1) {
			out[m[1]] = true
		}
		return out
	}
	deploy := set("apps.go", `ctx\.Features\[deployment\.(Feature\w+)\] =`)
	source := set("../../deployment/delivery.go", `\b(Feature\w+),`)
	for name := range deploy {
		if !except[name] && !source[name] {
			t.Error("a CD planning does not set", name)
		}
	}
	ctx := deployment.PlanningContext{Features: map[string]bool{}}
	deployment.DeliveryVerdicts(&ctx, nil)
	if len(deploy) < 10 || len(ctx.Features) != len(source) {
		t.Fatal("the lists did not read", len(deploy), len(source), len(ctx.Features))
	}
}
