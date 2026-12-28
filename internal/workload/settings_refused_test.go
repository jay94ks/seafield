// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// A container whose settings change the engine refused is still removed.
func TestManagerRemovesAContainerWhoseSettingsWereRefused(t *testing.T) {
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
	f.onStop = func(*http.Request) error {
		f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-28T07:00:00Z", FinishedAt: "2026-11-28T07:01:00Z"}
		return nil
	}
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, &f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	refused := errors.New("the engine refuses the change")
	m.driver.UpdateRunning = func(context.Context, string, engine.RunningUpdate) (engine.RunningUpdateResult, error) {
		return engine.RunningUpdateResult{}, refused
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
	if err = m.Desired("task", 2, 1, &rotated, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, "task"); !errors.Is(err, refused) {
		t.Fatal("the change was not refused:", err)
	}
	f.onInspect = nil
	if err = m.Desired("task", 3, 2, nil, 4); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err = m.Step(ctx, "task"); err != nil {
			t.Log(err)
		}
		r, _ := m.View("task")
		if r.State.Pending == nil && !r.State.Applied.Present {
			return
		}
		if f.removes > 0 {
			f.gone = true
		}
	}
	t.Fatal("not removed:", f.stops, f.removes, err)
}

// A container whose return to its created settings was refused is removed too:
// the spec then names no created values, though the container differs from it.
func TestManagerRemovesAContainerWhoseReturnOfSettingsWasRefused(t *testing.T) {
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
	f.onStop = func(*http.Request) error {
		f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-28T07:00:00Z", FinishedAt: "2026-11-28T07:01:00Z"}
		return nil
	}
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, &f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	refused := errors.New("the engine refuses the change")
	refuse := false
	m.driver.UpdateRunning = func(_ context.Context, _ string, u engine.RunningUpdate) (engine.RunningUpdateResult, error) {
		if refuse {
			return engine.RunningUpdateResult{}, refused
		}
		f.native.HostConfig.LogConfig = (&LogPolicy{Driver: "local", Options: map[string]string{"max-size": "50m", "max-file": "3"}}).Native()
		return engine.RunningUpdateResult{}, nil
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
	if err = m.Desired("task", 2, 1, &rotated, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, "task"); err != nil {
		t.Fatal("change", err)
	}
	refuse = true
	back := rotated.WithSettings(base.Settings())
	if back.Created != nil {
		t.Fatal("not the created values")
	}
	if err = m.Desired("task", 3, 1, &back, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, "task"); !errors.Is(err, refused) {
		t.Fatal("the change was not refused:", err)
	}
	f.onInspect = nil
	if err = m.Desired("task", 4, 3, nil, 4); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err = m.Step(ctx, "task"); err != nil {
			t.Log(err)
		}
		r, _ := m.View("task")
		if r.State.Pending == nil && !r.State.Applied.Present {
			return
		}
		if f.removes > 0 {
			f.gone = true
		}
	}
	t.Fatal("not removed:", f.stops, f.removes, err)
}
