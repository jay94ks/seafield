// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/logsub"
)

// holdEachApp runs step for every item of one owner-pass stage. An item whose
// step fails is held and the next item goes on, so one app's failure does not
// stop the other apps' stages or the managed TUN and Bridge sources after
// them. A held app logs once when it is held (the stage and the error; again
// only if the error changes) and once when it is released. A step that
// changed committed state ends the stage at once, as before: the pass starts
// again from the committed view. The failures come back joined.
func holdEachApp[T any](stage string, items []T, who func(T) (tenant, app string), step func(T) (changed bool, err error)) (bool, error) {
	var failures error
	for _, it := range items {
		tenant, app := who(it)
		key := "pass/" + stage + "/" + tenant + "/" + app
		changed, err := step(it)
		if err != nil {
			logsub.WaitEnter(logsub.Engine, key, "held: %v", err)
			failures = errors.Join(failures, fmt.Errorf("%s %s/%s: %w", stage, tenant, app, err))
			continue
		}
		logsub.WaitExit(logsub.Engine, key, "released")
		if changed {
			return true, failures
		}
	}
	return false, failures
}

// holdStage is holdEachApp for a stage that has no apps to tell apart: its
// failure is logged once and joined into the pass's waits, and the pass goes on.
func holdStage(stage string, err error) error {
	key := "pass/" + stage
	if err == nil {
		logsub.WaitExit(logsub.Engine, key, "released")
		return nil
	}
	logsub.WaitEnter(logsub.Engine, key, "held: %v", err)
	return fmt.Errorf("%s: %w", stage, err)
}

// readBarrier passes err through for an owner pass that reads the committed
// state: a failure ends the pass (nothing can be planned without the state)
// and its reason is logged once per change; a success forgets the last reason,
// so the same failure after a recovery logs again.
func readBarrier(what string, err error) error {
	key := "pass/read/" + what
	if err == nil {
		logsub.ClearChanged(logsub.Engine, key)
		return nil
	}
	logsub.Changed(logsub.Engine, key, "the owner pass cannot continue: reading %s failed: %v", what, err)
	return err
}
