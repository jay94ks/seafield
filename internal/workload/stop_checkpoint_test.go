// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// Native/Bridge are fixtures; Manager, original A2 Start/Remove checkpoint and
// actual DB recovery are reused. This does not assert real Docker closure.
func TestNormalRemoveRetainsOriginalStopDispatchAcrossReplyLossAndSameDB(t *testing.T) {
	f := makeStartFixture(t)
	f.onStart = func() error {
		f.native.State = &container.State{Running: true, Status: container.StateRunning}
		return nil
	}
	f.onStop = func(r *http.Request) error {
		if r.URL.Query().Get("t") != "10" || r.URL.Query().Get("signal") != "SIGTERM" {
			t.Fatal("lost original default/inherited Stop policy")
		}
		return io.ErrUnexpectedEOF // The original stays Running until a later observation.
	}
	path := filepath.Join(t.TempDir(), "workload.db")
	m, err := OpenManager(path, f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err != nil {
		t.Fatal(err)
	}
	if err = m.Desired("task", 2, 1, nil, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err == nil {
		t.Fatal("Stop response loss became successful Remove")
	}
	r, err := m.View("task")
	var receipt containerRetirement
	if err != nil || json.Unmarshal(r.Retirement, &receipt) != nil || !receipt.StopSent || receipt.NativeID != f.native.ID || r.Checkpoint == nil || !r.State.Applied.Present || r.State.Pending == nil || r.State.Pending.ID != 2 {
		t.Fatal("original Stop receipt/Start checkpoint/lifetime lost", err)
	}
	_ = m.Close()
	m, err = OpenManager(path, f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.stops != 1 || f.removes != 0 {
		t.Fatal("Running original resent Stop or removed resources", err)
	}
	f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-14T01:00:00Z", FinishedAt: "2026-11-14T01:00:01Z"}
	if err = m.Step(context.Background(), "task"); err != nil || f.stops != 1 || f.removes != 1 {
		t.Fatal("late original exit did not settle same Remove", err)
	}
	if _, ok := stopSentAt.Load(f.native.ID); ok {
		t.Fatal("the record of a finished stop was kept")
	}
	r, err = m.View("task")
	if err != nil || r.State.Pending != nil || r.State.Applied.Present || r.Checkpoint != nil || len(r.Retirement) != 0 || r.State.LastID != 2 {
		t.Fatal("closure did not settle original operation", err)
	}
}

func TestRetirementUsesOriginalStartNativeWhenAlreadyGoneAndGuardsLegacyRename(t *testing.T) {
	f := makeStartFixture(t)
	d := &DockerDriver{Engine: f.engine, Network: f.bridge}
	op := f.op
	op.Kind, op.ID = reconcile.Remove, 2
	f.gone = true // The original name is absent, but an owned native can be renamed.
	f.listItems = []container.Summary{{ID: f.native.ID, Names: []string{"renamed-original"}}}
	if out, err := d.RemoveCheckpoint(context.Background(), "task", op, nil, func([]byte) error { return nil }); out != reconcile.EffectUnknown || !errors.Is(err, reconcile.ErrPending) || f.lists != 1 {
		t.Fatal("legacy name absence hid a still-owned original", err)
	}
	start, _ := json.Marshal(containerStart{Schema: 1, Native: f.native.ID})
	f.listItems = nil // Later the exact original has actually disappeared too.
	d.startCheckpoint = &reconcile.EffectCheckpoint{Operation: 1, Target: op.Target, Data: start}
	var proof []byte
	op.Kind, op.ID, op.Phase = reconcile.Apply, 1, reconcile.Retiring
	closed, err := d.Retire(context.Background(), "task", op, nil, func(raw []byte) error { proof = append([]byte(nil), raw...); return nil })
	var receipt containerRetirement
	if err != nil || !closed || json.Unmarshal(proof, &receipt) != nil || receipt.NativeID != f.native.ID || f.stops != 0 || f.removes != 0 || f.lists != 1 {
		t.Fatal("positive original Start ID was lost before retirement/absence", err)
	}
}

// stopResendFixture runs a normal Remove of a Running original whose first
// stop the engine does not answer, with the stop clock under the test's hand.
func stopResendFixture(t *testing.T, firstStop func() error) (*Manager, *startFixture, *time.Time) {
	t.Helper()
	f := makeStartFixture(t)
	f.onStart = func() error {
		f.native.State = &container.State{Running: true, Status: container.StateRunning}
		return nil
	}
	f.onStop = func(*http.Request) error { return firstStop() }
	clock := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	oldNow, oldFirst := retireNow, retireFirstPass
	retireNow = func() time.Time { return clock }
	retireFirstPass = clock
	t.Cleanup(func() { retireNow, retireFirstPass = oldNow, oldFirst })
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err != nil {
		t.Fatal(err)
	}
	if err = m.Desired("task", 2, 1, nil, 4); err != nil {
		t.Fatal(err)
	}
	return m, f, &clock
}

func TestStopIsSentAgainOnlyAfterTheGracePeriodAndMargin(t *testing.T) {
	failing := true
	m, f, clock := stopResendFixture(t, func() error {
		if failing {
			return io.ErrUnexpectedEOF // the call did not reach the engine
		}
		return nil
	})
	if err := m.Step(context.Background(), "task"); err == nil || f.stops != 1 {
		t.Fatal("the first stop was not tried once", err)
	}
	// Just inside the grace period (10s) and the margin: no second stop.
	*clock = clock.Add(10*time.Second + stopResendMargin - time.Second)
	if err := m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.stops != 1 {
		t.Fatal("a second stop went before the grace period and margin had passed", err, f.stops)
	}
	// After them the same stop goes again, once.
	failing = false
	*clock = clock.Add(2 * time.Second)
	if err := m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.stops != 2 {
		t.Fatal("the stop that never took was not sent again", err, f.stops)
	}
	// It is a healthy but slow stop now: inside its own grace, nothing more.
	*clock = clock.Add(3 * time.Second)
	if err := m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.stops != 2 {
		t.Fatal("a slow but healthy stop was sent twice", err, f.stops)
	}
	if at, ok := stopSentAt.Load(f.native.ID); !ok || !at.(time.Time).Equal(clock.Add(-3*time.Second)) {
		t.Fatal("the time of the last stop was not kept")
	}
	// The receipt stays the format older builds read.
	r, err := m.View("task")
	var receipt map[string]any
	if err != nil || json.Unmarshal(r.Retirement, &receipt) != nil || len(receipt) != 5 {
		t.Fatal("the receipt grew a field", err, receipt)
	}
}

func TestStopMarkNotSentByThisProcessCountsFromItsStart(t *testing.T) {
	m, f, clock := stopResendFixture(t, func() error { return io.ErrUnexpectedEOF })
	if err := m.Step(context.Background(), "task"); err == nil || f.stops != 1 {
		t.Fatal("the first stop was not tried once", err)
	}
	// A restart: this process has not sent that stop itself.
	stopSentAt.Delete(f.native.ID)
	r, err := m.View("task")
	if err != nil {
		t.Fatal(err)
	}
	raw := r.Retirement
	d := &DockerDriver{Engine: f.engine, Network: f.bridge}
	op := f.op
	op.Kind, op.ID, op.Phase = reconcile.Remove, 2, reconcile.Dispatched
	d.startCheckpoint = r.Checkpoint
	save := func([]byte) error { return nil }
	// This process has only just started: wait.
	if closed, err := d.Retire(context.Background(), "task", op, raw, save); closed || !errors.Is(err, reconcile.ErrPending) || f.stops != 1 {
		t.Fatal("a stop mark this process did not send was stopped again at once", err, f.stops)
	}
	*clock = clock.Add(10*time.Second + stopResendMargin + time.Second)
	if _, err := d.Retire(context.Background(), "task", op, raw, save); f.stops != 2 {
		t.Fatal("a stop mark this process did not send was never stopped again", err, f.stops)
	}
}
