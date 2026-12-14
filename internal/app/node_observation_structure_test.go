// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/observability"
)

// The numbers a node measures each round must not make a structural
// change; state, capacity and versions must.
func TestObservationStructureIgnoresMeasured(t *testing.T) {
	u := func(v uint64) *uint64 { return &v }
	f := func(v float64) *float64 { return &v }
	host := func(cpu, mem uint64, version string) observability.Report {
		return observability.Report{Kind: "node-observation", Node: "a", Host: &observability.Host{Version: version, CPUCapacity: 4, CPUUsed: u(cpu), MemoryTotal: u(100), MemoryUsed: u(mem)}}
	}
	if observationStructure(host(1, 10, "v1")) != observationStructure(host(2, 20, "v1")) {
		t.Fatal("CPU/memory use is not structural")
	}
	if observationContent(host(1, 10, "v1")) == observationContent(host(2, 20, "v1")) {
		t.Fatal("the measured digest must still see the numbers")
	}
	if observationStructure(host(1, 10, "v1")) == observationStructure(host(1, 10, "v2")) {
		t.Fatal("a version change is structural")
	}
	disk := func(used, free uint64, mount string) observability.Report {
		return observability.Report{Kind: "node-observation", Node: "a", Disk: &observability.Disk{Source: "system", Mount: mount, Total: 100, Used: used, Free: free, Available: free}}
	}
	if observationStructure(disk(10, 90, "/")) != observationStructure(disk(20, 80, "/")) || observationStructure(disk(10, 90, "/")) == observationStructure(disk(10, 90, "/x")) {
		t.Fatal("disk use is measured, the mount is structural")
	}
	link := func(rtt float64, state string) observability.Report {
		return observability.Report{Kind: "node-observation", Node: "a", Link: &observability.Link{ID: "l", Peer: "b", State: state, RTTMillis: f(rtt)}}
	}
	if observationStructure(link(1, "up")) != observationStructure(link(2, "up")) || observationStructure(link(1, "up")) == observationStructure(link(1, "down")) {
		t.Fatal("RTT is measured, link state is structural")
	}
}

// A structural notice is due when the structure changes or the last one is
// observationResend old, and carries the same digest otherwise.
func TestObservationStructureDue(t *testing.T) {
	u := func(v uint64) *uint64 { return &v }
	rep := func(cpu uint64, version string) observability.Report {
		return observability.Report{Kind: "node-observation", Node: "a", Host: &observability.Host{Version: version, CPUCapacity: 4, CPUUsed: u(cpu)}}
	}
	var r Runtime
	now := time.Now()
	d1, ok := r.observationStructureDue("id", rep(1, "v1"), now)
	if !ok || d1 == "" {
		t.Fatal("first notice is due")
	}
	if _, ok := r.observationStructureDue("id", rep(2, "v1"), now.Add(time.Second)); ok {
		t.Fatal("a measured number is not a structural notice")
	}
	if d, ok := r.observationStructureDue("id", rep(2, "v1"), now.Add(observationResend)); !ok || d != d1 {
		t.Fatal("resend carries the same digest", d, d1)
	}
	if d, ok := r.observationStructureDue("id", rep(2, "v2"), now.Add(observationResend+time.Second)); !ok || d == d1 {
		t.Fatal("a version change is a new digest", d)
	}
}
