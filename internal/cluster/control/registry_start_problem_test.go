// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A registry whose owner cannot start the run says why, and a build waiting
// to publish there fails at once with that reason instead of at its time
// limit (lab 2026-11-29: a Volume kept from the old cluster).
func TestRegistryStartProblemIsShownAndEndsWaitingBuilds(t *testing.T) {
	f, plan := buildJobFixture(t)
	f.apply("manager", "begin-image-build", 0, plan.Change, state.Applied)
	work, err := f.p.ImageBuildJobWork(f.s, plan.Spec.Scope.Root.Key, ImageBuildJobWorkQuery{Tenant: "tenant", ID: "build-one", At: 3})
	if err != nil || !work.Allowed {
		t.Fatal("a starting registry should not block yet", work.Blocked, err)
	}
	problem := func(code string) RegistryReport {
		return RegistryReport{Tenant: "tenant", ID: "private", Action: "start-problem", SpecRevision: 1, Generation: 1, StartProblem: &RegistryStartProblem{Code: code, At: 3}}
	}
	registryReportFixture(t, f, problem("SOMETHING"), state.Forbidden)
	registryReportFixture(t, f, problem(RegistryDataForeign), state.Applied)
	registryReportFixture(t, f, problem(RegistryDataForeign), state.ConditionFailed) // said once
	rows, _, err := f.p.RegistryPage(f.s, f.sessions["manager"], 3, "tenant", "")
	if err != nil || len(rows) == 0 || rows[0].StartProblem == nil || rows[0].StartProblem.Code != RegistryDataForeign {
		t.Fatal("page lacks the start problem", rows, err)
	}
	work, err = f.p.ImageBuildJobWork(f.s, plan.Spec.Scope.Root.Key, ImageBuildJobWorkQuery{Tenant: "tenant", ID: "build-one", At: 3})
	if err != nil || work.Allowed || work.Blocked != "REGISTRY_UNAVAILABLE" || work.RegistryProblem != RegistryDataForeign {
		t.Fatal("build kept waiting on a registry that cannot start", work.Allowed, work.Blocked, work.RegistryProblem, err)
	}
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: "private", Action: "serving", SpecRevision: 1, Generation: 1, Observation: &RegistryObservation{Boot: [32]byte{1}, Certificate: [32]byte{2}}}, state.Applied)
	rows, _, _ = f.p.RegistryPage(f.s, f.sessions["manager"], 3, "tenant", "")
	if rows[0].StartProblem != nil {
		t.Fatal("serving did not clear the start problem")
	}
	registryReportFixture(t, f, problem(RegistryDataDamaged), state.ConditionFailed) // already serving
}

// A second registry on an authority or port in use is refused with that
// reason, not as a changed revision (lab 2026-11-29).
func TestRegistryEndpointConflictsSayWhy(t *testing.T) {
	f, spec := registryFixture(t)
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Applied)
	other := spec
	other.ID = "second"
	other.Volume.Registry = "second"
	f.apply("manager", "create-volume", 0, volumeFact(t, other.Volume, "node-a", f.node), state.Applied)
	f.apply("manager", "put-registry", 0, RegistryPut{other}, state.RegistryAuthorityInUse)
	other.Authority = "second.example.test:5443"
	f.apply("manager", "put-registry", 0, RegistryPut{other}, state.RegistryPortInUse)
	if state.RejectionReason(state.RegistryAuthorityInUse) != "REGISTRY_AUTHORITY_IN_USE" || state.RejectionReason(state.VolumeInUse) != "VOLUME_IN_USE" {
		t.Fatal("reasons")
	}
}

// A registry made on a deleted registry's authority is the one images and
// builds use (lab 2026-11-29: builds pushed to the deleted one's authority
// were refused as "SFCP identity or purpose denied").
func TestNewRegistryOnADeletedOnesAuthorityIsSelected(t *testing.T) {
	f, spec := registryFixture(t)
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Applied)
	f.apply("manager", "stop-registry", 1, RegistrySelection{spec.Tenant, spec.ID}, state.Applied)
	f.apply("manager", "delete-registry", 2, RegistrySelection{spec.Tenant, spec.ID}, state.Applied)
	q := ImageResolveQuery{Ref: spec.Authority + "/team/app:release"}
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	resolveTrust(t, f, []access.TrustRule{{Registry: spec.Authority, Repository: "**"}})
	read, err := f.p.PlanImageResolve(f.s, f.sessions["manager"], 3, "tenant", q, owner)
	if err != nil || read.Target.Kind != "managed" || read.Target.Source != spec.ID || read.Target.Code != "UNAVAILABLE" {
		t.Fatal("a deleted registry's authority became an anonymous read", read.Target, err)
	}
	next := spec
	next.ID = "second"
	next.Volume.Registry = "second"
	f.apply("manager", "create-volume", 0, volumeFact(t, next.Volume, "node-a", f.node), state.Applied)
	f.apply("manager", "put-registry", 0, RegistryPut{next}, state.Applied)
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: "second", Action: "reserve", SpecRevision: 1, Generation: 1}, state.Applied)
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: "second", Action: "serving", SpecRevision: 1, Generation: 1, Observation: &RegistryObservation{Boot: [32]byte{1}, Certificate: [32]byte{2}}}, state.Applied)
	read, err = f.p.PlanImageResolve(f.s, f.sessions["manager"], 3, "tenant", q, owner)
	if err != nil || read.Target.Source != "second" || read.Target.Code != "" || read.Target.Managed == nil {
		t.Fatal("the deleted registry still won its authority", read.Target, err)
	}
}
