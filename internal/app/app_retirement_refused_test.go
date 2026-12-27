// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/desired"
)

// A retirement whose finish is refused on every pass holds its own app only:
// the managed pass goes on to the steps behind the retirements. Here the next
// one that can fail without native adapters is tenant isolation, which has no
// store.
func verifyRefusedRetirementHoldsOnlyItsApp(t *testing.T, ctx context.Context, r *Runtime, read func() state.State, userOp func(string, string, uint64, any, ...state.Code) state.Result) {
	t.Helper()
	apps := func() control.Apps {
		a, err := r.controlPolicy.Apps(read())
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	r.owner = desired.Owner(r.controlPolicy.Cluster, r.Identity.Public)
	refused := 0
	r.refuseProgress = func(report control.AppProgress) error {
		if report.Action != "retire-finish" {
			return nil
		}
		refused++
		return errors.New("test refuses retire-finish")
	}
	i, _ := apps().Inventory("tenant", "app")
	userOp("refused-down", "down-app", i.Revision(), control.AppDown{Tenant: "tenant", App: "app", Operation: "stop-refused"})
	for n := 0; refused == 0; n++ {
		if n == 16 {
			t.Fatal("the retirement never reached its finish")
		}
		_, _, _ = r.reconcileAppRetirements(ctx, cluster.View{State: read()}, apps())
	}
	before := refused
	err := r.reconcileManaged(cluster.View{State: read()})
	if refused == before || err == nil || !strings.Contains(err.Error(), "test refuses retire-finish") {
		t.Fatal("the pass did not meet the refusal", refused, err)
	}
	if !strings.Contains(err.Error(), "original isolation store requires reopening") {
		t.Fatal("the refused retirement ended the managed pass", err)
	}
}
