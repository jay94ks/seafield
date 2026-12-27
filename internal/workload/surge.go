// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/storage"
)

// A surge (devel/design/zero-downtime-apply.md) runs two generations of one
// Task on this server for a while. The new generation starts under the Task
// key as usual; the original's journal record is parked under ParkedKey
// first, where it is stepped with its own identity (the Task key, its own
// generation) until it is stopped and gone.

const parkedSeparator = "#surge/"

// ParkedKey is where the original generation of key is kept during a surge.
func ParkedKey(key string, generation uint64) string {
	return key + parkedSeparator + strconv.FormatUint(generation, 10)
}

// ParkedTask splits a ParkedKey; ok is false for any other key.
func ParkedTask(parked string) (key string, generation uint64, ok bool) {
	key, rest, found := strings.Cut(parked, parkedSeparator)
	if !found || key == "" {
		return "", 0, false
	}
	generation, err := strconv.ParseUint(rest, 10, 64)
	return key, generation, err == nil && generation > 0 && ParkedKey(key, generation) == parked
}

// parkedDriver steps a parked record with the identity of the Task it came
// from: every native name, label, lease and pin is derived from the Task key.
type parkedDriver struct {
	d   *DockerDriver
	key string
}

func (p parkedDriver) Execute(ctx context.Context, _ string, op reconcile.Operation) (reconcile.Outcome, error) {
	return p.d.Execute(ctx, p.key, op)
}
func (p parkedDriver) Recover(ctx context.Context, _ string, op reconcile.Operation) (reconcile.Outcome, error) {
	return p.d.Recover(ctx, p.key, op)
}
func (p parkedDriver) Retire(ctx context.Context, _ string, op reconcile.Operation, receipt []byte, save func([]byte) error) (bool, error) {
	return p.d.Retire(ctx, p.key, op, receipt, save)
}
func (p parkedDriver) RemoveCheckpoint(ctx context.Context, _ string, op reconcile.Operation, receipt []byte, save func([]byte) error) (reconcile.Outcome, error) {
	return p.d.RemoveCheckpoint(ctx, p.key, op, receipt, save)
}
func (p parkedDriver) ExecuteCheckpoint(ctx context.Context, _ string, op reconcile.Operation, save func([]byte) error) (reconcile.Outcome, error) {
	return p.d.ExecuteCheckpoint(ctx, p.key, op, save)
}
func (p parkedDriver) RecoverCheckpoint(ctx context.Context, _ string, op reconcile.Operation, save func([]byte) error) (reconcile.Outcome, error) {
	return p.d.RecoverCheckpoint(ctx, p.key, op, save)
}

// Park moves the running original generation of key aside so its new
// generation can start next to it. It refuses unless that generation is
// applied, settled and still desired; a record already parked stays.
func (m *Manager) Park(key string, generation uint64) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if _, _, ok := ParkedTask(key); ok || generation == 0 {
		return reconcile.ErrMove
	}
	return m.journal.Move(key, ParkedKey(key, generation), func(r reconcile.Record) bool {
		s := r.State
		return s.Pending == nil && !s.Stopped && s.Applied.Present && s.Applied.Generation == generation && s.Desired.Resource == s.Applied
	})
}

// ParkAbandoned moves aside a generation a takeover left behind so that the
// new one can follow it. Unlike Park it takes one that stopped or never
// settled; an operation still in flight refuses.
func (m *Manager) ParkAbandoned(key string, generation uint64) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if _, _, ok := ParkedTask(key); ok || generation == 0 {
		return reconcile.ErrMove
	}
	return m.journal.Move(key, ParkedKey(key, generation), func(r reconcile.Record) bool {
		s := r.State
		return s.Pending == nil && s.Applied.Present && s.Applied.Generation == generation
	})
}

// NeverStarted reports whether r still wants generation and no container of it
// was ever applied.
func NeverStarted(r reconcile.Record, generation uint64) bool {
	s := r.State
	return generation != 0 && s.Pending == nil && !s.Applied.Present && s.Desired.Present && s.Desired.Generation == generation
}

// ParkNeverStarted moves aside a generation a takeover left behind that was
// wanted and never got a container, so that RetireParked can end it and the
// new one can follow it.
func (m *Manager) ParkNeverStarted(key string, generation uint64) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if _, _, ok := ParkedTask(key); ok {
		return reconcile.ErrMove
	}
	return m.journal.Move(key, ParkedKey(key, generation), func(r reconcile.Record) bool {
		return NeverStarted(r, generation)
	})
}

// Parked reads the parked original generation of key.
func (m *Manager) Parked(key string, generation uint64) (reconcile.Record, error) {
	return m.journal.Read(ParkedKey(key, generation))
}

// ParkUnfinished moves aside a generation whose Apply never finished, so that
// RetireParked turns it round instead of carrying it on. Turning round ends
// only when the engine shows the container, so see StepAbandoned.
func (m *Manager) ParkUnfinished(key string, generation uint64) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if _, _, ok := ParkedTask(key); ok || generation == 0 {
		return reconcile.ErrMove
	}
	return m.journal.Move(key, ParkedKey(key, generation), func(r reconcile.Record) bool {
		s := r.State
		return s.Pending != nil && s.Pending.Kind == reconcile.Apply && s.Pending.Target.Generation == generation && (!s.Applied.Present || s.Applied.Generation == generation)
	})
}

// StepAbandoned settles the unfinished Apply of an abandoned generation. With
// no container of it in the engine (read now) and no start on record, nothing
// is waited for: the Apply is settled as not applied, without creating
// anything. With a container, the Apply is carried on, and when that fails the
// record is moved aside to be turned round (parked).
func (m *Manager) StepAbandoned(ctx context.Context, key string, generation uint64) (parked bool, err error) {
	gone, settled, err := m.settleUncreated(ctx, key, generation)
	if settled || err != nil {
		return false, err
	}
	stepErr := m.Step(ctx, key)
	if stepErr == nil || gone {
		return false, stepErr
	}
	if err = m.ParkUnfinished(key, generation); err != nil {
		return false, errors.Join(stepErr, err)
	}
	return true, nil
}

// settleUncreated records the pending Apply of generation, which has no
// container, as not applied and returns what it held. The engine is read under
// controlMu, so no Step of this manager is creating meanwhile; gone is that
// reading. It does not settle an Apply that may still have something on the
// way: one with a start on record, or whose Volume create was prepared.
func (m *Manager) settleUncreated(ctx context.Context, key string, generation uint64) (gone, settled bool, err error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	gone, err = m.GenerationGone(ctx, key, generation)
	if err != nil || !gone {
		return gone, false, err
	}
	r, err := m.journal.Read(key)
	if err != nil {
		return gone, false, err
	}
	p := r.State.Pending
	if p == nil || p.Kind != reconcile.Apply || p.Target.Generation != generation || r.State.Applied.Present || r.Checkpoint != nil {
		return gone, false, nil
	}
	err = m.journal.Step(ctx, key, uncreatedDriver{m.driver})
	if errors.Is(err, reconcile.ErrPending) {
		return gone, false, nil
	}
	return gone, err == nil, err
}

// uncreatedDriver settles an Apply whose container does not exist. It never
// reaches the engine's create.
type uncreatedDriver struct{ d *DockerDriver }

func (u uncreatedDriver) Execute(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	s, id, err := u.d.parameters(key, op)
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	return u.d.beforeCreateFailed(ctx, s, id, key, op, nil)
}

func (u uncreatedDriver) Recover(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	return u.Execute(ctx, key, op)
}

// RetireParked stops and removes the parked original generation of key.
// revision is the Task object's revision that superseded it.
func (m *Manager) RetireParked(ctx context.Context, key string, revision, generation uint64) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	parked := ParkedKey(key, generation)
	r, err := m.journal.Read(parked)
	if err != nil {
		return err
	}
	if r.State.Desired.Present || r.State.Desired.Retiring != generation {
		// The parked record's revisions are its own: the retirement is past
		// whatever it wanted before.
		if err = m.journal.Desired(parked, reconcile.Desired{Revision: max(revision, r.State.Desired.Revision+1), Retiring: generation}, r.Capacity); err != nil {
			return err
		}
		if r, err = m.journal.Read(parked); err != nil {
			return err
		}
	}
	driver := *m.driver
	driver.startCheckpoint = r.Checkpoint
	driver.applied = r.State.Applied
	return m.journal.Step(ctx, parked, parkedDriver{d: &driver, key: key})
}

// ParkedGone reports whether the parked original generation of key is
// stopped, released and absent from the engine; its successor may still
// run.
func (m *Manager) ParkedGone(ctx context.Context, key string, generation uint64) (bool, error) {
	r, err := m.journal.Read(ParkedKey(key, generation))
	if err != nil {
		return false, err
	}
	s := r.State
	if s.GenerationFloor != generation || s.Pending != nil || s.Applied.Present || s.Desired.Present || len(r.Consumers) != 0 {
		return false, nil
	}
	return m.driver.Engine.GoneGeneration(ctx, "container", key, generation)
}

// GenerationGone reports whether no container of key's generation is left in
// the engine, whichever record holds the key now. A surged original whose
// parked record was dropped is checked this way next to its successor.
func (m *Manager) GenerationGone(ctx context.Context, key string, generation uint64) (bool, error) {
	if generation == 0 {
		return false, nil
	}
	return m.driver.Engine.GoneGeneration(ctx, "container", key, generation)
}

// ForgetParked drops the parked original generation of key once ParkedGone
// holds for it, and reports whether it is gone. A missing parked record is
// gone too: it was dropped before, or never existed on this server.
func (m *Manager) ForgetParked(ctx context.Context, key string, generation uint64) (bool, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	gone, err := m.ParkedGone(ctx, key, generation)
	if errors.Is(err, storage.ErrMissing) {
		return true, nil
	}
	if err != nil || !gone {
		return false, err
	}
	err = m.journal.Drop(ParkedKey(key, generation), func(r reconcile.Record) bool {
		s := r.State
		return s.GenerationFloor == generation && !s.Applied.Present && !s.Desired.Present
	})
	return err == nil, err
}
