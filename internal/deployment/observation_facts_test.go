// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func factsExecution(t *testing.T) (*executionFixture, string) {
	x := restartingExecution(t, LifecycleCheck{ID: "all-ready", Phase: contract.Readiness, Interval: "10s", Timeout: "1s", LifecycleTemplate: LifecycleTemplate{Builtin: "depends_on", Parameters: LifecycleParameters(`{"services":["web"],"condition":"service_healthy"}`)}})
	x.e.d.Facts = true
	for _, step := range x.b.Steps() {
		s, _ := x.e.Stage(step.Key)
		if s.Result == nil || s.Result.Code != state.Applied {
			x.completeStep(step.Key)
		}
	}
	key, required, _, _ := x.e.appCheckCoordinator()
	if !required {
		t.Fatal("no app check coordinator")
	}
	return x, key
}

// A fact-only run takes the check verdict without its clock, refuses the old
// form and any clock, and renews unchanged facts however time moves.
func TestFactOnlyObservationRules(t *testing.T) {
	x, key := factsExecution(t)
	pass := x.observation(key, true, false)
	pass.AppChecks = &AppCheckResult{Program: x.b.d.Checkers.Digest(), Status: contract.Pass}
	if !pass.Facts {
		t.Fatal("fixture observation is not in the fact-only form")
	}
	if why, err := x.e.observeRefusal(x.e.Revision(), signCompletion(x, pass), x.now); err != nil {
		t.Fatal("fact-only pass refused:", why)
	}
	// A clock in the stored fact is refused.
	for name, mutate := range map[string]func(*Observation){
		"ValidUntil": func(o *Observation) { o.AppChecks.ValidUntil = int64(x.now)*1000 + 10_000 },
		"LastCheck.At": func(o *Observation) {
			o.TaskFact = &containerops.TaskFact{Name: "web", State: "running", LastCheck: &containerops.TaskCheck{Checker: "c", Status: "pass", At: x.now}}
		},
	} {
		o := pass
		copy := *pass.AppChecks
		o.AppChecks = &copy
		mutate(&o)
		if why, err := x.e.observeRefusal(x.e.Revision(), signCompletion(x, o), x.now); err == nil || why != "OBSERVATION_CLOCK" {
			t.Fatalf("%s: want OBSERVATION_CLOCK, got %q %v", name, why, err)
		}
	}
	// The other form is refused both ways.
	old := pass
	old.Facts = false
	if why, err := x.e.observeRefusal(x.e.Revision(), signCompletion(x, old), x.now); err == nil || why != "OBSERVATION_FORM" {
		t.Fatalf("old form in a fact-only run: %q %v", why, err)
	}
	// Renewals: later sequence and time, same facts.
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x, pass), x.now))
	stored, _ := x.e.Stage(key)
	next := pass
	next.Sequence, next.At = pass.Sequence+5, pass.At+400
	if !ObservationRenews(*stored.Observation, signCompletion(x, next)) {
		t.Fatal("an unchanged fact-only observation was not a renewal")
	}
	failed := next
	failed.AppChecks = &AppCheckResult{Program: x.b.d.Checkers.Digest(), Status: contract.Fail}
	if ObservationRenews(*stored.Observation, signCompletion(x, failed)) {
		t.Fatal("a changed verdict was a renewal")
	}
	// The verdict holds without a clock: the Execution can finish.
	if outcome := x.e.appCheckOutcome(stored.Observation, x.now+100_000); outcome != contract.Pass {
		t.Fatalf("a fact-only pass lapsed by itself: %v", outcome)
	}
}

// An old run keeps the old rules: the old form is accepted and a fact-only
// observation is refused.
func TestOldRunKeepsTheOldObservationForm(t *testing.T) {
	x := restartingExecution(t, LifecycleCheck{ID: "all-ready", Phase: contract.Readiness, Interval: "10s", Timeout: "1s", LifecycleTemplate: LifecycleTemplate{Builtin: "depends_on", Parameters: LifecycleParameters(`{"services":["web"],"condition":"service_healthy"}`)}})
	for _, step := range x.b.Steps() {
		s, _ := x.e.Stage(step.Key)
		if s.Result == nil || s.Result.Code != state.Applied {
			x.completeStep(step.Key)
		}
	}
	key, _, _, maxFresh := x.e.appCheckCoordinator()
	o := x.observation(key, true, false)
	o.AppChecks = &AppCheckResult{Program: x.b.d.Checkers.Digest(), Status: contract.Pass, ValidUntil: int64(x.now)*1000 + maxFresh}
	if why, err := x.e.observeRefusal(x.e.Revision(), signCompletion(x, o), x.now); err != nil {
		t.Fatal("old form refused in an old run:", why)
	}
	facts := o
	facts.Facts = true
	facts.AppChecks = &AppCheckResult{Program: x.b.d.Checkers.Digest(), Status: contract.Pass}
	if why, err := x.e.observeRefusal(x.e.Revision(), signCompletion(x, facts), x.now); err == nil || why != "OBSERVATION_FORM" {
		t.Fatalf("fact-only form in an old run: %q %v", why, err)
	}
}

// After the activation a new run over an open old-form run is refused; once
// the old run is closed (or a run is fact-only) a deploy begins.
func TestNewRunRefusedOverOpenOldFormRun(t *testing.T) {
	x := runFixture(t)
	ctx := contextFor(t, x.f)
	inv, err := NewInventory(x.f.cluster, "tenant", "php-mysql", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	inv, err = inv.Begin(inv.Revision(), x.f.c, ctx, x.b, "operation", "submitter", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.OpenOldForm() {
		t.Fatal("a run begun without the activation is not an old-form run")
	}
	ctx.Features = map[string]bool{FeatureObservationFacts: true}
	for k, v := range contextFor(t, x.f).Features {
		ctx.Features[k] = v
	}
	_, err = inv.Begin(inv.Revision(), x.f.c, ctx, x.b, "replacement", "submitter", 1, false)
	var in *InputError
	if err == nil || !errors.As(err, &in) || in.Code != "OBSERVATION_FORM_OLD" {
		t.Fatalf("want OBSERVATION_FORM_OLD, got %v", err)
	}
	// Without the activation the old behaviour is unchanged.
	if _, err = inv.Begin(inv.Revision(), x.f.c, contextFor(t, x.f), x.b, "replacement", "submitter", 1, false); errors.As(err, &in) && in.Code == "OBSERVATION_FORM_OLD" {
		t.Fatal("refused without the activation")
	}
}

// A new numeric field on an observation is a possible clock. This list is the
// reviewed set; adding a field fails here until it is judged fact or clock.
func TestObservationNumericFieldsAreReviewed(t *testing.T) {
	reviewed := map[string]string{
		"Sequence":   "renewal counter, never judged, ignored by ObservationRenews",
		"At":         "kept stored, never judged in the fact form",
		"Revision":   "app revision, a fact",
		"Pins":       "pinned count, a fact",
		"StartedAt":  "container start time, changes only on restart (a fact)",
		"Generation": "task generation, a fact that changes only on redeploy",
	}
	rt := reflect.TypeOf(Observation{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		switch f.Type.Kind() {
		case reflect.Uint64, reflect.Int64, reflect.Uint32, reflect.Int:
			if _, ok := reviewed[f.Name]; !ok {
				t.Fatalf("Observation.%s is numeric and unreviewed: fact or clock? (R14)", f.Name)
			}
		}
	}
}
