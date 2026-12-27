// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// A rollout that surges and changes the listener keeps the committed listener
// only when its entry names app-surge-ingress. Without it the stored record
// has neither field, so it encodes as before the feature.
func TestSurgeIngressRecordIsMarkedOnlyWithTheFeature(t *testing.T) {
	for _, on := range []bool{false, true} {
		x := redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
			ctx.Gateways[srvA] = ctx.Gateways[srvB]
			routeSetFixture(t, lineB)(f, input, ctx)
			input.Sfc.Ingress.Node = lineB.Node
		}, func(input *Compose) {
			web := input.Services["web"]
			web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
			input.Services["web"] = web
			more := lineB
			more.Path = "/more"
			input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB, more}
		}, func(ctx *PlanningContext) {
			ctx.Features[FeatureTaskSurge] = true
			ctx.Features[FeatureIngressRouteSet] = true
			ctx.Features[FeatureIngressLineClose] = true
			ctx.Features[FeatureSurgeIngress] = on
		}, true)
		if x.beginErr != nil {
			t.Fatal(x.beginErr)
		}
		if x.e.d.Replacement == nil || !slices.ContainsFunc(x.e.d.Replacement.Plan.Waves, func(w ReplacementWave) bool { return w.Surge }) {
			t.Fatalf("not a surge: %+v", x.e.d.Replacement)
		}
		raw, err := x.a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		marked, kept := bytes.Contains(raw, []byte(`"SurgeIngress"`)), bytes.Contains(raw, []byte(`"Kept"`))
		if marked != on || kept != on {
			t.Fatalf("feature %v: marked %v kept %v", on, marked, kept)
		}
	}
}
