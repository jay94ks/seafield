// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

// The requests in flight of an ingress change with every request. They are
// live, not a fact, so two reports that differ only in them are one fact and
// the second is a renewal over SFCP, never a Raft write.
func TestIngressReportIgnoresRequestsInFlight(t *testing.T) {
	backends := []deployment.ObjectRef{{Key: "task/t/a/web", Generation: 1, Revision: 2}}
	report := func(seq, at uint64, requests int) deployment.Observation {
		o := deployment.Observation{Sequence: seq, At: at, Facts: true, Healthy: true}
		ingressFacts(&o, ingress.Observation{Started: true, Requests: requests}, backends, nil)
		return o
	}
	stored := report(1, 100, 1)
	for i, requests := range []int{2, 3, 2, 0} {
		next := report(uint64(i)+2, 130+uint64(i)*30, requests)
		if observationNeedsWrite(&stored, next) {
			t.Fatal("a change of requests in flight wrote to Raft", requests)
		}
	}
	// A real change of the facts still writes.
	changed := report(9, 400, 1)
	changed.IngressDrained = backends
	if !observationNeedsWrite(&stored, changed) {
		t.Fatal("a drained backend did not write")
	}
}
