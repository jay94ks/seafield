// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

func TestObservationEventsPreserveFilesystemAndMeshIdentifiers(t *testing.T) {
	filesystem := observability.FilesystemID("node-a", "public-filesystem")
	old := observability.Report{Node: "node-a", At: 1000, Disk: &observability.Disk{ID: filesystem, Total: 1000, Available: 100}}
	current := old
	current.At = 2000
	current.Disk = &observability.Disk{ID: filesystem, Total: 1000, Available: 99}
	rows := observationEvents(&old, current)
	if len(rows) != 1 || rows[0].Event.Kind != "node-resource-low" || rows[0].Event.Target.FilesystemID != filesystem || !rows[0].Event.Valid() {
		t.Fatal("disk event lost original filesystem identity")
	}
	if rows := observationEvents(&current, current); len(rows) != 0 {
		t.Fatal("unchanged low sample became repeated incidents")
	}
	pair := observability.PairID("node-a", "node-b")
	current = observability.Report{Node: "node-a", At: 32000, Link: &observability.Link{ID: pair, Peer: "node-b", State: "down", LastHandshakeAt: 1000, LastChangeAt: 2000, Outages: []observability.Outage{{StartedAt: 2000}}}}
	rows = observationEvents(nil, current)
	if len(rows) != 2 || rows[0].Event.Kind != "tunnel-down" || rows[1].Event.Kind != "node-unreachable" {
		t.Fatal("retained outage/unreachable signals missing")
	}
	for _, row := range rows {
		if row.Event.Target.PairID != pair || !row.Event.Valid() {
			t.Fatal("link event lost original PairID")
		}
	}
	current.At--
	if rows := observationEvents(nil, current); len(rows) != 1 || rows[0].Event.Kind != "tunnel-down" {
		t.Fatal("node unreachable emitted before down threshold")
	}
}

func TestMemoryEventRequiresMeasuredCrossing(t *testing.T) {
	total, before, after := uint64(1000), uint64(899), uint64(900)
	previous := observability.Report{Node: "node-a", At: 1000, Host: &observability.Host{MemoryTotal: &total, MemoryUsed: &before}}
	current := observability.Report{Node: "node-a", At: 2000, Host: &observability.Host{MemoryTotal: &total, MemoryUsed: &after}}
	rows := observationEvents(&previous, current)
	if len(rows) != 1 || rows[0].Event.Detail.Resource != "memory" || !rows[0].Event.Valid() {
		t.Fatal("memory crossing missing")
	}
	if len(observationEvents(&current, current)) != 0 {
		t.Fatal("unchanged memory sample repeated event")
	}
	current.Host.MemoryUsed = nil
	if len(observationEvents(&previous, current)) != 0 {
		t.Fatal("missing measurement fabricated resource risk")
	}
}

// Planned restarts and short gaps are not node-down: only a link down for the
// liveness verdict (30s) is, wherever the report is sampled (disconnect-1216:
// 13s and 25s restarts alerted, 7s and 10s ones did not).
func TestNodeUnreachableFollowsTheLivenessVerdict(t *testing.T) {
	pair := observability.PairID("node-a", "node-b")
	at := func(down uint64) observability.Report {
		return observability.Report{Node: "node-a", At: 2000 + down, Link: &observability.Link{ID: pair, Peer: "node-b", State: "down", LastHandshakeAt: 1000, LastChangeAt: 2000}}
	}
	unreachable := func(r observability.Report) bool {
		for _, row := range observationEvents(nil, r) {
			if row.Event.Kind == "node-unreachable" {
				return true
			}
		}
		return false
	}
	for _, down := range []uint64{7000, 10000, 13000, 25000, 29999} {
		if unreachable(at(down)) {
			t.Fatalf("a %dms gap was reported as node-unreachable", down)
		}
	}
	if !unreachable(at(30000)) {
		t.Fatal("a gap of the liveness verdict was not reported")
	}
}

// A node outside the stable voter configuration says nothing about quorum
// (12-16 13:19: vps-1 lost the leader, jay2 stayed leader at term 61).
func TestOnlyAVoterReportsQuorumRisk(t *testing.T) {
	voters := []string{"jay1", "jay2", "jay3", "jay4"}
	if reportsQuorumRisk("vps-1", voters) {
		t.Fatal("a non-voter reported quorum risk")
	}
	if reportsQuorumRisk("", voters) || reportsQuorumRisk("jay1", nil) {
		t.Fatal("an unknown view reported quorum risk")
	}
	if !reportsQuorumRisk("jay2", voters) {
		t.Fatal("a voter did not report")
	}
}

// A peer that announced its shutdown is not unreachable until it outlasts the
// bound; then the alert is stamped at the bound and carries the shutdown time.
func TestPlannedStopIsAnOutageOnlyPastTheBound(t *testing.T) {
	pair := observability.PairID("node-a", "node-b")
	at := func(down, shutdownAt uint64) observability.Report {
		return observability.Report{Node: "node-a", At: 2000 + down, Link: &observability.Link{ID: pair, Peer: "node-b", State: "down", LastHandshakeAt: 1000, LastChangeAt: 2000, ShutdownAt: shutdownAt}}
	}
	unreachable := func(r observability.Report) []derivedObservationEvent {
		var out []derivedObservationEvent
		for _, row := range observationEvents(nil, r) {
			if row.Event.Kind == "node-unreachable" {
				out = append(out, row)
			}
		}
		return out
	}
	for _, down := range []uint64{31000, 4 * 60000, plannedStopBoundMillis - 1} {
		if len(unreachable(at(down, 1990))) != 0 {
			t.Fatalf("a planned stop of %dms alerted", down)
		}
	}
	rows := unreachable(at(6*60000, 1990))
	if len(rows) != 1 {
		t.Fatal("a planned stop past the bound did not alert", rows)
	}
	e := rows[0].Event
	if e.At != 2000+plannedStopBoundMillis || e.Detail.Value != 1990 || e.Detail.Reason != "planned stop exceeded 5m" || !e.Valid() {
		t.Fatalf("alert stamped or described wrongly: %+v", e)
	}
	// The same outage reported later is the same event (same tag).
	if again := unreachable(at(9*60000, 1990)); len(again) != 1 || again[0].Tag != rows[0].Tag {
		t.Fatal("the planned-stop alert is not stable across reports")
	}
	// No signal: the 30s verdict, as before.
	if len(unreachable(at(30000, 0))) != 1 {
		t.Fatal("an unplanned loss did not alert at 30s")
	}
}
