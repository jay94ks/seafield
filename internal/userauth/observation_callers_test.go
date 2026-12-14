// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/observability"
)

func TestObservationReadsCountPerMethod(t *testing.T) {
	calls := 0
	s := Service{NodeObservations: func(context.Context, cluster.View) ([]observability.Report, []string, error) {
		calls++
		return nil, nil, nil
	}}
	before := ObservationReads()["test.method"]
	w := countObservationReads(s, "test.method")
	for i := 0; i < 3; i++ {
		_, _, _ = w.NodeObservations(context.Background(), cluster.View{})
	}
	if calls != 3 || ObservationReads()["test.method"] != before+3 {
		t.Fatalf("calls %d count %d", calls, ObservationReads()["test.method"]-before)
	}
	if got := countObservationReads(Service{}, "x"); got.NodeObservations != nil {
		t.Fatal("wrapped a nil source")
	}
}
