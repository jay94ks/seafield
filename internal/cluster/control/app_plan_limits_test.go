// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A plan whose step would only wait for its server's limits is refused with the
// reason the owner waits with.
func TestPlanRefusesAServerWithNoConnectionsOrConsumers(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	request := AppPlanRequest{Document: volumeConflictDocument("app", false), Project: "app", Deployment: "deploy"}
	plan := func() error {
		_, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", request)
		return err
	}
	if err := plan(); err != nil {
		t.Fatal("within the limits", err)
	}
	limit := func(id string, consumers int) {
		resources, _ := f.p.Resources(f.s)
		l, _ := resources.Quotas.Limit("tenant", "node-a")
		expected := l.Revision
		l.Revision, l.MaxConsumers = 0, consumers
		f.apply(id, "set-node-quota", expected, l, state.Applied)
	}
	limit("no-consumers", 0)
	err := plan()
	var input *deployment.InputError
	resources, _ := f.p.Resources(f.s)
	want := NodeConnectionsRefusal(resources.Quotas, "tenant", "node-a")
	if !errors.As(err, &input) || input.Code != "NODE_CONNECTIONS_NOT_ALLOWED" || input.Path != want || !strings.Contains(want, "node-a") {
		t.Fatal("no connections", err, want)
	}
}

// Consumers of other apps that fill a volume refuse the plan.
func TestPlanRefusesAFullVolume(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	f.apply("foreign-reader", "acquire-volume", f.core().Revision(), VolumeAcquire{Scope: f.scope, Consumer: "other-app-task", Generation: 7}, state.Applied)
	request := AppPlanRequest{Document: volumeConflictDocument("app", true), Project: "app", Deployment: "deploy"}
	plan := func() error {
		_, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", request)
		return err
	}
	if err := plan(); err != nil {
		t.Fatal("room for one more", err)
	}
	resources, _ := f.p.Resources(f.s)
	l, _ := resources.Quotas.Limit("tenant", "node-a")
	expected := l.Revision
	l.Revision, l.MaxConsumers = 0, 1
	f.apply("one-consumer", "set-node-quota", expected, l, state.Applied)
	var input *deployment.InputError
	if err := plan(); !errors.As(err, &input) || input.Code != "VOLUME_CONSUMERS_FULL" || !strings.Contains(input.Path, "allows 1") {
		t.Fatal("full volume", err)
	}
}

func TestDNSGroupsRefusal(t *testing.T) {
	full := func(n int) Apps {
		g := make([]appDNSGroup, n)
		g[0] = appDNSGroup{Tenant: "tenant", App: "held", Network: "services"}
		return Apps{network: &appNetworkState{Groups: g}}
	}
	if reason := dnsGroupsRefusal(full(maxDNSGroups), "tenant", "new"); reason != "the cluster holds 1024 of 1024 DNS groups" {
		t.Fatal("full", reason)
	}
	if dnsGroupsRefusal(full(maxDNSGroups), "tenant", "held") != "" || dnsGroupsRefusal(full(maxDNSGroups-1), "tenant", "new") != "" || dnsGroupsRefusal(Apps{}, "tenant", "new") != "" {
		t.Fatal("refused an app that has a group or has room")
	}
}
