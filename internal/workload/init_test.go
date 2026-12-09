// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/engine"

	"github.com/moby/moby/api/types/container"
)

// init: true asks the engine for its init as PID 1. A container made
// without it reports Init nil or false, and both mean off.
func TestTaskInitCreateAndDrift(t *testing.T) {
	f, b := twoNetworkFixture(t)
	d := DockerDriver{Engine: f.engine, Network: b}
	id, _ := f.engine.Identity("container", "task", f.op.Target)
	leases, err := d.inspectNetworks(context.Background(), f.spec, id)
	if err != nil {
		t.Fatal(err)
	}
	options, err := d.options(context.Background(), f.spec, id, "task", 1)
	if err != nil || options.HostConfig.Init != nil {
		t.Fatal("Task without init asked the engine for one", err)
	}
	on := f.spec
	on.Init = true
	if options, err = d.options(context.Background(), on, id, "task", 1); err != nil || options.HostConfig.Init == nil || !*options.HostConfig.Init {
		t.Fatal("init: true not sent to the engine", err)
	}
	off, yes := false, true
	for name, c := range map[string]struct {
		native *bool
		spec   bool
		match  bool
	}{
		"nil off": {nil, false, true}, "false off": {&off, false, true}, "true on": {&yes, true, true},
		"nil on": {nil, true, false}, "false on": {&off, true, false}, "true off": {&yes, false, false},
	} {
		got := f.native
		host := *f.native.HostConfig
		host.Init = c.native
		got.HostConfig = &host
		s := f.spec
		s.Init = c.spec
		if d.matchContainer(context.Background(), got, s, id, leases, nil) != c.match {
			t.Fatal("init match", name)
		}
		drifted := false
		for _, item := range driftOf(t, s, got) {
			drifted = drifted || item == "init"
		}
		if drifted == c.match {
			t.Fatal("init drift", name)
		}
	}
}

func driftOf(t *testing.T, s ContainerSpec, got container.InspectResponse) []string {
	t.Helper()
	filter, err := containerops.NewRedactor(io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer filter.Destroy()
	detail, err := containerDetail(s, engine.Identity{Name: strings.TrimPrefix(got.Name, "/")}, got, nil, nil, nil, nil, containerops.DetailDeclaration{}, filter)
	if err != nil {
		t.Fatal(err)
	}
	return detail.Drift
}
