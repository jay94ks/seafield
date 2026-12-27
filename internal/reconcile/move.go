// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/storage"
)

// ErrMove refuses a Move whose source does not qualify or whose target is
// taken.
var ErrMove = errors.New("journal record cannot move")

// Move puts the record of from under the key to in one synchronous write, so
// a crash leaves it under exactly one of them. accept sees the record first
// and refuses the move by returning false. to must hold no record. It is how
// a surge parks the original generation of a Task (devel/design/
// zero-downtime-apply.md) while the new generation starts under from.
func (j *Journal) Move(from, to string, accept func(Record) bool) error {
	j.life.RLock()
	defer j.life.RUnlock()
	if from == to {
		return ErrMove
	}
	src, err := j.entry(from, false)
	if err != nil {
		return err
	}
	dst, err := j.entry(to, true)
	if err != nil {
		return err
	}
	first, second := src, dst
	if to < from {
		first, second = dst, src
	}
	first.step.Lock()
	defer first.step.Unlock()
	second.step.Lock()
	defer second.step.Unlock()
	if src.failed || dst.failed {
		return ErrJournalUncertain
	}
	if src.r.Schema == 0 {
		return storage.ErrMissing
	}
	if dst.r.Schema != 0 || accept != nil && !accept(cloneRecord(src.r)) {
		return ErrMove
	}
	r := cloneRecord(src.r)
	if err := validateRecord(r); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err = j.db.Write(map[string][]byte{"resource/" + from: nil, "resource/" + to: b}); err != nil {
		src.fail()
		dst.fail()
		return errors.Join(ErrJournalUncertain, err)
	}
	// At no moment is the record under neither key.
	dst.publish(r)
	src.publish(Record{})
	return nil
}

// Drop removes the record of key in one synchronous write once accept takes
// it. A record with a pending operation or a consumer is never dropped. It is
// how a surge forgets the parked original generation of a Task once that
// generation is stopped and gone from the engine, so parked records do not
// pile up in the journal.
func (j *Journal) Drop(key string, accept func(Record) bool) error {
	j.life.RLock()
	defer j.life.RUnlock()
	e, err := j.entry(key, false)
	if err != nil {
		return err
	}
	e.step.Lock()
	defer e.step.Unlock()
	if e.failed {
		return ErrJournalUncertain
	}
	if e.r.Schema == 0 {
		return storage.ErrMissing
	}
	if e.r.State.Pending != nil || len(e.r.Consumers) != 0 || accept == nil || !accept(cloneRecord(e.r)) {
		return ErrMove
	}
	if err = j.db.Write(map[string][]byte{"resource/" + key: nil}); err != nil {
		e.fail()
		return errors.Join(ErrJournalUncertain, err)
	}
	e.publish(Record{})
	return nil
}
