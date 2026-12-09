// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// Z7 through the real Manager and journal: changing the log rotation limits
// sends only those values to the engine's running update on the same
// container; the native identity stays the created one.
func TestManagerChangesLogRotationInPlace(t *testing.T) {
	f := makeStartFixture(t)
	base := f.spec
	base.Logging = &LogPolicy{Driver: "local", Options: map[string]string{"max-size": "10m", "max-file": "3"}}
	raw, _ := json.Marshal(base)
	id, err := f.engine.Identity("container", "task", reconcile.Resource{Present: true, Generation: 1, Spec: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	f.native.Name, f.native.Config.Labels = "/"+id.Name, id.Labels
	f.native.HostConfig.LogConfig = base.Logging.Native()
	f.onStart = func() error {
		f.native.State = &container.State{Running: true, Status: container.StateRunning, StartedAt: "2026-11-28T07:00:00Z", Pid: 77}
		return nil
	}
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, &f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	var updates []engine.RunningUpdate
	m.driver.UpdateRunning = func(_ context.Context, native string, u engine.RunningUpdate) (engine.RunningUpdateResult, error) {
		if native != f.native.ID {
			t.Error("running update for another container", native)
		}
		updates = append(updates, u)
		for k, v := range u.LogOpts {
			f.native.HostConfig.LogConfig.Config[k] = v
		}
		return engine.RunningUpdateResult{LogConfig: f.native.HostConfig.LogConfig}, nil
	}
	ctx := context.Background()
	if err = m.Desired("task", 1, 1, &base, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, "task"); err != nil {
		t.Fatal("original start", err)
	}
	settings := base.Settings()
	settings.Logging = &LogPolicy{Driver: "local", Options: map[string]string{"max-size": "50m", "max-file": "3"}}
	rotated := base.WithSettings(settings)
	if rotated.Created == nil || rotated.Created.Logging.Options["max-size"] != "10m" {
		t.Fatal("created logging not kept", rotated.Created)
	}
	if err = m.Desired("task", 2, 1, &rotated, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, "task"); err != nil {
		t.Fatal("in-place log rotation", err)
	}
	r, _ := m.View("task")
	if len(updates) != 1 || updates[0].Healthcheck != nil || !reflect.DeepEqual(updates[0].LogOpts, map[string]string{"max-size": "50m"}) || f.starts != 1 || f.removes != 0 || r.State.Applied.Spec != r.State.Desired.Spec {
		t.Fatal("log rotation did not update the same container with only the changed value", updates, f.starts, f.removes)
	}
	if err = m.Step(ctx, "task"); err != nil || len(updates) != 1 {
		t.Fatal("maintenance after the update changed it again", updates, err)
	}
}

// Z2 healthcheck: the driver sends the target's whole healthcheck for an
// in-place settings Apply, nothing for any other, and an engine without the
// running update fails the Apply with that reason instead of replacing.
func TestSyncRunningSendsTheHealthcheckOnlyInPlace(t *testing.T) {
	f := makeStartFixture(t)
	process := &Process{ImageID: "sha256:" + strings.Repeat("a", 64), Command: []string{"/job"}, User: "10001:10001", Healthcheck: &container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 10 * time.Second}}
	base := f.spec
	base.Process, base.Command = process, nil
	resource := func(s ContainerSpec) reconcile.Resource {
		b, _ := json.Marshal(s)
		return reconcile.Resource{Present: true, Generation: 1, Spec: string(b)}
	}
	settings := base.Settings()
	settings.Healthcheck = &container.HealthConfig{Test: []string{"CMD-SHELL", "check"}, Interval: 30 * time.Second}
	next := base.WithSettings(settings)
	original, target := resource(base), resource(next)
	if !inPlaceSettings(original, target) {
		t.Fatal("a healthcheck change is not an in-place settings Apply")
	}
	if TaskIdentityResource(original).Spec != TaskIdentityResource(target).Spec {
		t.Fatal("the healthcheck change moved the native identity")
	}
	f.native.Config.Healthcheck = process.Healthcheck
	f.native.State = &container.State{Running: true, Status: container.StateRunning}
	var sent []engine.RunningUpdate
	d := &DockerDriver{Engine: f.engine, previous: &original, UpdateRunning: func(_ context.Context, _ string, u engine.RunningUpdate) (engine.RunningUpdateResult, error) {
		sent = append(sent, u)
		return engine.RunningUpdateResult{}, nil
	}}
	id := engine.Identity{Name: strings.TrimPrefix(f.native.Name, "/")}
	if _, err := d.syncRunning(context.Background(), next, id, target, f.native); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !reflect.DeepEqual(sent[0].Healthcheck, settings.Healthcheck) || sent[0].LogOpts != nil {
		t.Fatal("healthcheck not sent whole and alone", sent)
	}
	d.previous = nil
	if _, err := d.syncRunning(context.Background(), next, id, target, f.native); err != nil || len(sent) != 1 {
		t.Fatal("running update sent outside an in-place settings Apply", sent, err)
	}
	d.previous = &original
	d.UpdateRunning = func(context.Context, string, engine.RunningUpdate) (engine.RunningUpdateResult, error) {
		return engine.RunningUpdateResult{}, engine.ErrRunningUpdateUnsupported
	}
	if _, err := d.syncRunning(context.Background(), next, id, target, f.native); !errors.Is(err, engine.ErrRunningUpdateUnsupported) {
		t.Fatal("an engine without the running update did not fail the Apply with that reason", err)
	}
}

// A Created recorded before healthcheck and logging changed in place (#1560:
// limits only) keeps the native identity when one of them changes later.
func TestOldCreatedKeepsTheIdentityWhenTheHealthcheckChanges(t *testing.T) {
	f := makeStartFixture(t)
	base := f.spec
	base.Command = nil
	base.Process = &Process{ImageID: "sha256:" + strings.Repeat("a", 64), Command: []string{"/job"}, User: "10001:10001", Healthcheck: &container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 10 * time.Second}}
	base.Logging = &LogPolicy{Driver: "local", Options: map[string]string{"max-size": "10m"}}
	resource := func(s ContainerSpec) reconcile.Resource {
		b, _ := json.Marshal(s)
		return reconcile.Resource{Present: true, Generation: 1, Spec: string(b)}
	}
	identity := TaskIdentityResource(resource(base)).Spec
	old := base
	old.Memory = base.Memory * 2
	old.Created = &CreatedSettings{Memory: base.Memory, NanoCPU: base.NanoCPU}
	if TaskIdentityResource(resource(old)).Spec != identity {
		t.Fatal("fixture: the old Created does not keep the identity")
	}
	settings := old.Settings()
	settings.Healthcheck = &container.HealthConfig{Test: []string{"CMD-SHELL", "check"}}
	settings.Logging = &LogPolicy{Driver: "local", Options: map[string]string{"max-size": "50m"}}
	next := old.WithSettings(settings)
	if TaskIdentityResource(resource(next)).Spec != identity {
		t.Fatal("a healthcheck and logging change over an old Created moved the native identity")
	}
	if !inPlaceSettings(resource(old), resource(next)) {
		t.Fatal("the change is not an in-place settings Apply")
	}
	if old.Created.Healthcheck != nil {
		t.Fatal("WithSettings changed the original's Created")
	}
}
