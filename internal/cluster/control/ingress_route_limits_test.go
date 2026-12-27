// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

type fakeLimitSource struct {
	app string
	err error
}

func (f fakeLimitSource) Scope() deployment.AppScope {
	return deployment.AppScope{Tenant: "tenant", App: f.app}
}

func (f fakeLimitSource) IngressRouteLimits() (map[string]ingress.RouteLimits, error) {
	return map[string]ingress.RouteLimits{"slot": {TimeoutMS: 1}}, f.err
}

// An app whose lines cannot be read is left out; the others are applied.
func TestIngressRouteLimitsSkipAnUnreadableApp(t *testing.T) {
	got := collectIngressRouteLimits([]ingressLimitSource{fakeLimitSource{"bad", errors.New("unreadable")}, fakeLimitSource{"good", nil}})
	if len(got) != 1 || got[ingress.AppSlot{Tenant: "tenant", App: "good", Slot: "slot"}].TimeoutMS != 1 {
		t.Fatal(got)
	}
}
