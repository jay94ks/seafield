// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/deployment"
)

// permitDenialFor bounds how long a denial is reused when the committed state
// does not change: a denial may also come from a clock (a read that expired).
const permitDenialFor = 30 * time.Second

// permitDenialMax bounds the table; it is cleared when the state index moves.
const permitDenialMax = 4096

type permitDenialKey struct {
	index, epoch uint64
	method       string
	caller       [32]byte
	task, source deployment.ObjectRef
	digest       [32]byte
	dns          string
}

type permitDenial struct {
	err error
	at  time.Time
}

// permitDenials remembers the leader-side permit reads (app-native-permit,
// app-binding-permit) that were denied on one committed state. The verdict is a
// pure function of that state, so a caller retrying every second gets the same
// answer without the leader re-deriving it (a stuck app used to cost a whole
// pass of projection work per retry).
type permitDenials struct {
	mu    sync.Mutex
	index uint64
	epoch uint64
	rows  map[permitDenialKey]permitDenial
}

func (d *permitDenials) denied(k permitDenialKey, now time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.index != k.index || d.epoch != k.epoch {
		return nil
	}
	row, ok := d.rows[k]
	if !ok || now.Sub(row.at) > permitDenialFor {
		return nil
	}
	return row.err
}

func (d *permitDenials) deny(k permitDenialKey, err error, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.index != k.index || d.epoch != k.epoch || d.rows == nil || len(d.rows) >= permitDenialMax {
		d.index, d.epoch, d.rows = k.index, k.epoch, map[permitDenialKey]permitDenial{}
	}
	d.rows[k] = permitDenial{err, now}
}
