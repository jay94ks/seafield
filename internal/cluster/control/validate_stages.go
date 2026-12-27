// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// validateStage checks after as a whole, one stage at a time, and names the
// first stage that refuses it. A stage whose declared inputs are the same as
// when this process last ran it under the same Policy and it passed is not
// run again: the stage is a pure function of those inputs, so it would pass
// again (devel/design/incremental-validation.md 2–3.1). The verdict never
// depends on those records; they only save work.
func (p Policy) validateStage(before, after state.State, command state.Command) (string, error) {
	switch validateMode() {
	case validateFull:
		return p.runStages(before, after, command, false, nil)
	case validateShadow:
		return p.shadowStages(before, after, command)
	}
	return p.runStages(before, after, command, true, nil)
}

type validateModeValue uint8

const (
	validateIncremental validateModeValue = iota
	validateFull
	validateShadow
)

// SFC_VALIDATE=full turns stage skipping off on this node (same verdicts,
// more CPU). SFC_VALIDATE=shadow is for tests: every validation runs both
// ways, every stage records what it reads, and a verdict that differs or a
// read outside a stage's declared inputs panics.
var validateModeOnce = sync.OnceValue(func() validateModeValue {
	switch os.Getenv("SFC_VALIDATE") {
	case "full":
		return validateFull
	case "shadow":
		return validateShadow
	}
	return validateIncremental
})

var validateModeOverride atomic.Pointer[validateModeValue]

func validateMode() validateModeValue {
	if m := validateModeOverride.Load(); m != nil {
		return *m
	}
	return validateModeOnce()
}

// validation holds one run's decoded views. Each is decoded at most once,
// by the first stage that needs it, so a skipped stage costs nothing unless
// a later stage that runs needs its view.
type validation struct {
	p             Policy
	before, after state.State
	command       state.Command
	resources     lazy[Resources]
	volumes       lazy[Volumes]
	registries    lazy[Registries]
	roots         lazy[nodestorage.Catalog]
	vault         lazy[Vault]
	apps          lazy[Apps]
	projection    lazy[ResourceProjection]
	checkers      lazy[checker.Catalog]
	imageBuilds   lazy[ImageBuildCatalog]
}

type lazy[T any] struct {
	done bool
	v    T
	err  error
}

// get decodes the view once. Its error names the stage that owns the view,
// so a later stage that decodes a view first (its owner was skipped) still
// reports the owner's name, as when every stage ran.
func (l *lazy[T]) get(stage string, f func() (T, error)) (T, error) {
	if !l.done {
		l.v, l.err = f()
		var owned viewError
		if l.err != nil && !errors.As(l.err, &owned) {
			l.err = viewError{stage, l.err}
		}
		l.done = true
	}
	return l.v, l.err
}

// viewError is a view's decode error with the stage that owns the view.
type viewError struct {
	stage string
	err   error
}

func (e viewError) Error() string { return e.stage + ": " + e.err.Error() }
func (e viewError) Unwrap() error { return e.err }

func (v *validation) Resources() (Resources, error) {
	return v.resources.get("resources", func() (Resources, error) { return v.p.Resources(v.after) })
}
func (v *validation) Volumes() (Volumes, error) {
	return v.volumes.get("volumes", func() (Volumes, error) { return v.p.Volumes(v.after) })
}
func (v *validation) Registries() (Registries, error) {
	return v.registries.get("registries", func() (Registries, error) { return v.p.Registries(v.after) })
}
func (v *validation) Roots() (nodestorage.Catalog, error) {
	return v.roots.get("node-storage", func() (nodestorage.Catalog, error) { return v.p.NodeStorage(v.after) })
}
func (v *validation) Vault() (Vault, error) {
	return v.vault.get("vault", func() (Vault, error) { return v.p.Vault(v.after) })
}
func (v *validation) Apps() (Apps, error) {
	return v.apps.get("apps", func() (Apps, error) { return v.p.readOnlyApps(v.after) })
}
func (v *validation) ImageBuilds() (ImageBuildCatalog, error) {
	return v.imageBuilds.get("image-builds", func() (ImageBuildCatalog, error) { return v.p.imageBuildViews(v.after) })
}
func (v *validation) Checkers() (checker.Catalog, error) {
	return v.checkers.get("checkers", func() (checker.Catalog, error) { return v.p.Lifecycles(v.after) })
}

// These views all belong to this exact immutable candidate. Reusing their
// checked decodes avoids reparsing every app history for each invariant
// without caching across states or skipping any check.
func (v *validation) Projection() (ResourceProjection, error) {
	return v.projection.get("resource-projection", func() (ResourceProjection, error) {
		resources, err := v.Resources()
		if err != nil {
			return ResourceProjection{}, err
		}
		apps, err := v.Apps()
		if err != nil {
			return ResourceProjection{}, err
		}
		volumes, err := v.Volumes()
		if err != nil {
			return ResourceProjection{}, err
		}
		apps.takeoverInputs = v.command.Uses(buildinfo.From(buildinfo.AppTakeoverInputsV1))
		return v.p.projectResourcesShared(v.after, resources, apps, volumes)
	})
}

// validateCheck is one stage. inputs are the object key prefixes the stage
// reads (an exact key is its own prefix); other names the non-object parts
// of the State it may read (state.ReadEpoch and the like). A stage with
// always set reads before, the command, or a part that changes on every
// entry, so it runs every time.
type validateCheck struct {
	name string
	// record names the stage's pass record when two checks share a name.
	record string
	inputs []string
	other  []string
	always bool
	run    func(v *validation) error
	// failure replaces run's error in the result (checkers keeps its old
	// plain ErrCatalog).
	failure error
}

func stageFailure(name string) error {
	for _, c := range validateChecks {
		if c.name == name {
			return c.failure
		}
	}
	return nil
}

func ignore[T any](_ T, err error) error { return err }

var validateChecks = []validateCheck{
	{name: "node-shells", inputs: []string{"control/members", "control/node-shell"}, run: func(v *validation) error { return ignore(v.p.NodeShells(v.after)) }},
	{name: "certificates", inputs: []string{"control/certificates", "control/ingress-tree"}, run: func(v *validation) error { return ignore(v.p.Certificates(v.after)) }},
	{name: "ingress", inputs: []string{"control/ingress-management"}, run: func(v *validation) error { return ignore(v.p.IngressManagement(v.after)) }},
	{name: "image-builds", record: "image-build-views", inputs: []string{"control/access", "control/external-registries", "control/image-builds", "control/members", "control/registries", "control/vault"}, other: []string{state.ReadEpoch}, run: func(v *validation) error { return ignore(v.ImageBuilds()) }},
	{name: "image-builds", always: true, run: func(v *validation) error {
		if !imageBuildChangesTouched(v.before, v.after) {
			return nil
		}
		b, err := v.ImageBuilds()
		if err != nil {
			return err
		}
		return v.p.validateImageBuildChanges(v.before, v.after, b)
	}},
	{name: "registry-maintenance", inputs: []string{"control/registry-maintenance"}, run: func(v *validation) error { return ignore(v.p.RegistryMaintenanceJobs(v.after)) }},
	{name: "image-cache", inputs: []string{"control/image-cache"}, run: func(v *validation) error { return ignore(v.p.ImageCacheJobs(v.after)) }},
	{name: "tunnels", inputs: []string{"control/tunnel-reconnects"}, run: func(v *validation) error { return ignore(v.p.TunnelReconnections(v.after)) }},
	{name: "compactions", run: func(v *validation) error { return ignore(v.p.Compactions(v.after)) }},
	{name: "catalog", inputs: []string{"control/access", "control/members"}, run: func(v *validation) error { return ignore(v.p.Catalog(v.after)) }},
	{name: "tenant-retirements", run: func(v *validation) error { return v.p.validateTenantRetirements(v.after) }},
	{name: "members", inputs: []string{"control/members"}, run: func(v *validation) error { return ignore(v.p.Members(v.after)) }},
	{name: "resources", inputs: []string{"control/access", "control/features-used", "control/members", "control/resources"}, run: func(v *validation) error { return ignore(v.Resources()) }},
	{name: "volumes", inputs: []string{"control/access", "control/members", "control/volumes", "workload/volume"}, run: func(v *validation) error { return ignore(v.Volumes()) }},
	{name: "registries", inputs: []string{"control/access", "control/members", "control/registries"}, run: func(v *validation) error { return ignore(v.Registries()) }},
	{name: "external-registries", inputs: []string{"control/access", "control/external-registries", "control/members", "control/registries", "control/vault"}, run: func(v *validation) error { return ignore(v.p.ExternalRegistries(v.after)) }},
	{name: "registry-refs", inputs: []string{"control/access", "control/members", "control/features-used", "control/registries", "control/resources", "control/volumes", "workload/volume"}, run: func(v *validation) error {
		registries, err := v.Registries()
		if err != nil {
			return err
		}
		volumes, err := v.Volumes()
		if err != nil {
			return err
		}
		resources, err := v.Resources()
		if err != nil {
			return err
		}
		return v.p.validateRegistryRefs(registries, volumes, resources)
	}},
	{name: "node-storage", inputs: []string{"control/access", "control/members", "control/node-storage"}, run: func(v *validation) error { return ignore(v.Roots()) }},
	{name: "fixed-volumes", inputs: []string{"control/access", "control/members", "control/node-storage", "control/volumes", "workload/volume"}, run: func(v *validation) error {
		roots, err := v.Roots()
		if err != nil {
			return err
		}
		volumes, err := v.Volumes()
		if err != nil {
			return err
		}
		return v.p.validateFixedVolumes(roots, volumes)
	}},
	{name: "vault", inputs: []string{"control/access", "control/vault"}, run: func(v *validation) error { return ignore(v.Vault()) }},
	{name: "apps", run: func(v *validation) error { return ignore(v.Apps()) }},
	{name: "resource-projection", run: func(v *validation) error { return ignore(v.Projection()) }},
	{name: "app-commands", always: true, run: func(v *validation) error {
		apps, err := v.Apps()
		if err != nil {
			return err
		}
		return v.p.validateAppCommands(v.after, apps, v.command)
	}},
	{name: "task-dns", always: true, run: func(v *validation) error {
		projection, err := v.Projection()
		if err != nil {
			return err
		}
		return v.p.validateManagedTaskDNS(v.after, projection, v.command)
	}},
	{name: "checkers", failure: ErrCatalog, run: func(v *validation) error {
		checkers, err := v.Checkers()
		if err != nil {
			return err
		}
		apps, err := v.Apps()
		if err != nil {
			return err
		}
		return validateCheckerBindings(apps, checkers)
	}},
	{name: "app-bindings", run: func(v *validation) error {
		apps, err := v.Apps()
		if err != nil {
			return err
		}
		vault, err := v.Vault()
		if err != nil {
			return err
		}
		volumes, err := v.Volumes()
		if err != nil {
			return err
		}
		return v.p.validateAppBindings(apps, vault, volumes)
	}},
	{name: "move-uploads", run: func(v *validation) error {
		volumes, err := v.Volumes()
		if err != nil {
			return err
		}
		apps, err := v.Apps()
		if err != nil {
			return err
		}
		return v.p.validateMoveTargetUploads(volumes, apps)
	}},
	{name: "storage", inputs: []string{"control/storage"}, other: []string{state.ReadEpoch}, run: func(v *validation) error { return ignore(v.p.Storage(v.after)) }},
}

// A stage only reads views that an earlier stage already checked (the order
// above), so a view's error was already returned by that stage when the
// stage ran. When that stage was skipped the view passed before and, with
// the same inputs, decodes without error now; the later stage's inputs
// include the view's inputs, so it is either skipped too or decodes it.

// validatePass is what this process recorded when a stage last passed.
type validatePass struct {
	policy [32]byte
	marks  []state.ObjectsMark
	epoch  uint64
}

var validatePasses struct {
	mu     sync.Mutex
	stages map[string]validatePass
}

// policyKey covers every Policy field, unlike ID (which binds only the
// fields the engine root identity needs).
func (p Policy) policyKey() [32]byte {
	b, _ := json.Marshal(p)
	return sha256.Sum256(b)
}

func (c validateCheck) key() string {
	if c.record != "" {
		return c.record
	}
	return c.name
}

func (c validateCheck) skippable() bool {
	return !c.always && c.inputs != nil
}

func (c validateCheck) pass(s state.State, policy [32]byte) validatePass {
	marks := make([]state.ObjectsMark, len(c.inputs))
	for i, prefix := range c.inputs {
		marks[i] = s.ObjectsMark(prefix)
	}
	r := validatePass{policy: policy, marks: marks}
	if slices.Contains(c.other, state.ReadEpoch) {
		r.epoch = s.ModuleEpoch()
	}
	return r
}

func (r validatePass) same(o validatePass) bool {
	return r.policy == o.policy && r.epoch == o.epoch && slices.Equal(r.marks, o.marks)
}

// runStages runs every stage in order. skip allows stages whose inputs match
// their pass record to be skipped. logs, when set, gets one read log per
// stage and makes every stage run on its own recording copy of the states
// with fresh views, so the log holds everything the stage depends on.
func (p Policy) runStages(before, after state.State, command state.Command, skip bool, logs map[string]*state.ReadLog) (string, error) {
	laps := newValidateLaps()
	defer laps.done()
	policy := p.policyKey()
	v := &validation{p: p, before: before, after: after, command: command}
	for _, c := range validateChecks {
		var current validatePass
		skippable := c.skippable()
		if skippable {
			current = c.pass(after, policy)
			if skip && passed(c.key(), current) {
				validateSkipped.Add(1)
				continue
			}
		}
		run := v
		if logs != nil {
			log := &state.ReadLog{}
			logs[c.key()] = log
			// The before state is read only by "always" stages; record it
			// too so a declaration cannot hide a read of it.
			run = &validation{p: p, before: before.Recording(log), after: after.Recording(log), command: command}
		}
		if err := c.run(run); err != nil {
			name := c.name
			var owned viewError
			if errors.As(err, &owned) {
				name, err = owned.stage, owned.err
			}
			if failure := stageFailure(name); failure != nil {
				err = failure
			}
			return name, err
		}
		if skippable {
			record(c.key(), current)
		}
		laps.lap(c.name)
	}
	return "", nil
}

func passed(name string, current validatePass) bool {
	validatePasses.mu.Lock()
	defer validatePasses.mu.Unlock()
	r, ok := validatePasses.stages[name]
	return ok && r.same(current)
}

func record(name string, current validatePass) {
	validatePasses.mu.Lock()
	defer validatePasses.mu.Unlock()
	if validatePasses.stages == nil {
		validatePasses.stages = map[string]validatePass{}
	}
	validatePasses.stages[name] = current
}

// forgetValidatePasses drops every pass record (tests).
func forgetValidatePasses() {
	validatePasses.mu.Lock()
	defer validatePasses.mu.Unlock()
	validatePasses.stages = nil
}

// shadowStages runs the incremental validation, then the full one with
// every stage's reads recorded, and panics when the two disagree or a stage
// read something it did not declare.
func (p Policy) shadowStages(before, after state.State, command state.Command) (string, error) {
	stage, err := p.runStages(before, after, command, true, nil)
	logs := map[string]*state.ReadLog{}
	fullStage, fullErr := p.runStages(before, after, command, false, logs)
	if n := shadowCompared.Add(1); n%20 == 1 {
		shadowReport(n)
	}
	if stage != fullStage || (err == nil) != (fullErr == nil) {
		panic(fmt.Sprintf("incremental validation differs: incremental %q %v, full %q %v", stage, err, fullStage, fullErr))
	}
	for _, c := range validateChecks {
		log := logs[c.key()]
		if log == nil || !c.skippable() {
			continue
		}
		if why := c.undeclared(log); why != "" {
			panic(fmt.Sprintf("validation stage %s read %s, which it does not declare", c.name, why))
		}
	}
	return stage, err
}

// shadowReport writes how many validations this test process compared and
// how many stages the incremental runs skipped to
// $SFC_VALIDATE_REPORT/<pid>, so a shadow run can show it really ran.
// Every difference panics, so a finished run has none.
func shadowReport(compared int64) {
	dir := os.Getenv("SFC_VALIDATE_REPORT")
	if dir == "" {
		return
	}
	line := fmt.Sprintf("compared=%d skipped-stages=%d apps-books-compared=%d mismatches=0\n", compared, validateSkipped.Load(), appsShadowCompared.Load())
	_ = os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), []byte(line), 0o644)
}

// shadowCompared and validateSkipped count runs for tests.
var shadowCompared, validateSkipped atomic.Int64

// undeclared names the first read in log outside c's declared inputs.
func (c validateCheck) undeclared(log *state.ReadLog) string {
	covered := func(key string) bool {
		for _, prefix := range c.inputs {
			if strings.HasPrefix(key, prefix) {
				return true
			}
		}
		return false
	}
	for _, key := range log.Keys() {
		if !covered(key) {
			return "key " + key
		}
	}
	for _, prefix := range log.Prefixes() {
		if !covered(prefix) {
			return "prefix " + prefix
		}
	}
	for _, part := range log.Other() {
		if !slices.Contains(c.other, part) {
			return part
		}
	}
	return ""
}
