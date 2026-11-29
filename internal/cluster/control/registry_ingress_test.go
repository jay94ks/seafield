// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestRegistryIngressIsItsOwnRevisionAndNeverChangesTheRun(t *testing.T) {
	f, spec := registryFixture(t)
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Applied)
	before := registryEntry(t, f, spec)
	set := RegistryIngressSet{Tenant: spec.Tenant, ID: spec.ID}
	f.apply("manager", SetRegistryIngressAction, 0, set, state.ConditionFailed) // nothing to clear

	ingress := DefaultRegistryIngress(spec, "node-a", "external")
	if ingress.BlobLimits.BodyBytes != spec.Blobs.BlobBytes || ingress.BlobLimits.TimeoutMS != 6*60*60*1000 || ingress.BlobLimits.IdleMS != 2*60*1000 {
		t.Fatalf("blob defaults %+v", ingress.BlobLimits)
	}
	set.Ingress = &ingress
	f.apply("manager", SetRegistryIngressAction, 1, set, state.ConditionFailed) // stale revision
	f.apply("manager", SetRegistryIngressAction, 0, set, state.Applied)
	f.apply("manager", SetRegistryIngressAction, 1, set, state.ConditionFailed) // same again
	after := registryEntry(t, f, spec)
	if after.Revision != before.Revision || after.Spec != before.Spec || after.Generation != before.Generation {
		t.Fatal("an ingress change touched the registry's own revision or spec")
	}
	if after.Ingress == nil || *after.Ingress != ingress || after.IngressRevision != 1 {
		t.Fatalf("ingress not stored: %+v rev %d", after.Ingress, after.IngressRevision)
	}
	view := registryPublicView(after)
	if view.Ingress == nil || view.IngressRevision != 1 {
		t.Fatal("view hides the ingress mapping")
	}

	for name, mutate := range map[string]func(*RegistryIngress){
		"gateway":             func(i *RegistryIngress) { i.Gateway = "public" },
		"node":                func(i *RegistryIngress) { i.Node = "" },
		"no-idle":             func(i *RegistryIngress) { i.Limits.IdleMS = 0 },
		"timeout-cap":         func(i *RegistryIngress) { i.BlobLimits.TimeoutMS = maxRouteTimeoutMS + 1 },
		"body-cap":            func(i *RegistryIngress) { i.BlobLimits.BodyBytes = maxRouteBodyBytes + 1 },
		"response-cap":        func(i *RegistryIngress) { i.Limits.ResponseMS = maxRouteResponseMS + 1 },
		"negative-requests":   func(i *RegistryIngress) { i.Limits.Requests = -1 },
		"requests-cap":        func(i *RegistryIngress) { i.BlobLimits.Requests = maxRouteRequests + 1 },
		"idle-under-1s":       func(i *RegistryIngress) { i.BlobLimits.IdleMS = 999 },
		"idle-over-hour":      func(i *RegistryIngress) { i.BlobLimits.IdleMS = maxRouteIdleMS + 1 },
		"idle-under-response": func(i *RegistryIngress) { i.Limits.IdleMS, i.Limits.ResponseMS = 5000, 10000 },
	} {
		bad := ingress
		mutate(&bad)
		if bad.valid() {
			t.Fatalf("%s accepted", name)
		}
	}
	unknown := ingress
	unknown.Node = "node-z"
	f.apply("manager", SetRegistryIngressAction, 1, RegistryIngressSet{spec.Tenant, spec.ID, &unknown}, state.Forbidden) // not a node the manager may use

	f.apply("manager", SetRegistryIngressAction, 1, RegistryIngressSet{Tenant: spec.Tenant, ID: spec.ID}, state.Applied)
	if cleared := registryEntry(t, f, spec); cleared.Ingress != nil || cleared.IngressRevision != 2 || cleared.Revision != before.Revision {
		t.Fatal("clearing the mapping did not stick or touched the registry")
	}
}

func TestRegistryIngressProblemIsReportedByTheMappedNodeOnly(t *testing.T) {
	f, spec := registryFixture(t)
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Applied)
	problem := func(code string, revision uint64) RegistryReport {
		action := "ingress-problem"
		if code == "" {
			action = "ingress-ok"
		}
		return RegistryReport{Tenant: spec.Tenant, ID: spec.ID, Action: action, IngressProblem: &RegistryIngressProblem{Node: "node-a", Code: code, IngressRevision: revision, At: 3}}
	}
	registryReportFixture(t, f, problem(RegistryIngressTLSRequired, 1), state.ConditionFailed) // nothing mapped

	ingress := DefaultRegistryIngress(spec, "node-a", "external")
	f.apply("manager", SetRegistryIngressAction, 0, RegistryIngressSet{spec.Tenant, spec.ID, &ingress}, state.Applied)
	registryReportFixture(t, f, problem(RegistryIngressTLSRequired, 2), state.ConditionFailed) // another mapping
	other := problem(RegistryIngressTLSRequired, 1)
	other.IngressProblem.Node = "node-b"
	registryReportFixture(t, f, other, state.ConditionFailed)
	registryReportFixture(t, f, problem("", 1), state.ConditionFailed) // nothing to clear
	registryReportFixture(t, f, problem(RegistryIngressTLSRequired, 1), state.Applied)
	registryReportFixture(t, f, problem(RegistryIngressTLSRequired, 1), state.ConditionFailed) // same again
	if got := registryPublicView(registryEntry(t, f, spec)).IngressProblem; got == nil || got.Code != RegistryIngressTLSRequired || got.IngressRevision != 1 {
		t.Fatalf("problem not shown: %+v", got)
	}
	registryReportFixture(t, f, problem(RegistryIngressUnreachable, 1), state.Applied)
	registryReportFixture(t, f, problem("", 1), state.Applied)
	if got := registryEntry(t, f, spec).IngressProblem; got != nil {
		t.Fatalf("ingress-ok kept %+v", got)
	}

	// A new mapping drops the problem of the one it replaces.
	registryReportFixture(t, f, problem(RegistryIngressUnreachable, 1), state.Applied)
	ingress.Gateway = "local"
	f.apply("manager", SetRegistryIngressAction, 1, RegistryIngressSet{spec.Tenant, spec.ID, &ingress}, state.Applied)
	if got := registryEntry(t, f, spec); got.IngressProblem != nil || got.IngressRevision != 2 {
		t.Fatalf("problem survived the mapping change: %+v", got.IngressProblem)
	}

	for name, mutate := range map[string]func(*RegistryReport){
		"unknown-code":      func(r *RegistryReport) { r.IngressProblem.Code = "SOMETHING" },
		"ok-with-code":      func(r *RegistryReport) { r.Action = "ingress-ok" },
		"problem-no-code":   func(r *RegistryReport) { r.IngressProblem.Code = "" },
		"other-time":        func(r *RegistryReport) { r.IngressProblem.At = 4 },
		"on-another-action": func(r *RegistryReport) { r.Action = "drain" },
		"no-problem":        func(r *RegistryReport) { r.IngressProblem = nil },
	} {
		bad := problem(RegistryIngressUnreachable, 2)
		mutate(&bad)
		t.Run(name, func(t *testing.T) { registryReportFixture(t, f, bad, state.Forbidden) })
	}
}

func TestRegistryIngressRefusesRequestsAboveTheTenantLimit(t *testing.T) {
	f, spec := registryFixture(t)
	for _, q := range []struct {
		tenant   string
		requests int
	}{{"", 32}, {"tenant", 8}} { // the node's quota first: a tenant's may not exceed it
		tenant, requests := q.tenant, q.requests
		resources, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		limit, _ := resources.Quotas.Limit(tenant, "node-a")
		expected := limit.Revision
		limit.Revision, limit.MaxIngressRequests = 0, requests
		f.apply("admin", "set-node-quota", expected, limit, state.Applied)
	}
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Applied)
	if limit, err := f.p.TenantIngressRuntime(f.s, "tenant", "node-a"); err != nil || limit.MaxRequests != 8 {
		t.Fatal(limit, err)
	}
	ingress := DefaultRegistryIngress(spec, "node-a", "external")
	ingress.BlobLimits.Requests = 9
	f.apply("manager", SetRegistryIngressAction, 0, RegistryIngressSet{spec.Tenant, spec.ID, &ingress}, state.IngressLimitExceeded)
	ingress.BlobLimits.Requests = 8
	f.apply("manager", SetRegistryIngressAction, 0, RegistryIngressSet{spec.Tenant, spec.ID, &ingress}, state.Applied)
	if got := registryEntry(t, f, spec).Ingress; got.Limits.Requests != 0 {
		t.Fatalf("an unset Requests was not kept unset: %+v", got.Limits)
	}
}
