// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"maps"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// Each replica keeps the rows of its own service checks below this prefix. They
// stay outside checkerObservationPrefix because an sfcd that does not know
// replica rows requires every key there to be the one it computes itself.
const checkerReplicaPrefix = "checker/replica/"

// checkerRowAt says where a row that was read lies. Copies of one observation
// share it, so a save that moves the row is seen by all of them.
type checkerRowAt struct {
	key  string
	gone bool // deleted because the replica already had a row of its own
}

// checkerRowKey is where the row of a check belongs for the Task that runs it.
// App checks and checks of a single Task have the key without the Task.
func checkerRowKey(d checker.Definition, task string) string {
	if d.Scope != "" {
		if _, _, in, err := deployment.TaskFromKey(task); err == nil && in.Ordinal != 0 {
			r := d.Request
			return checkerReplicaPrefix + strings.Join([]string{r.Tenant, r.App, "service", d.Scope, in.Node, "r" + strconv.FormatUint(uint64(in.Ordinal), 10), r.Checker, string(r.Phase)}, "/")
		}
	}
	return checkerObservationKey(d)
}

// keptAt reports whether key is one this row may lie at: its own, or the one
// without the Task, which replicas on one server shared.
func (p checkerObservation) keptAt(key string) bool {
	d := p.Checkpoint.Definition
	return key == checkerRowKey(d, p.Task.Key) || key == checkerObservationKey(d)
}

// unsettled reports an active run or an open control, which are finished where
// the row lies before it moves.
func (p checkerObservation) unsettled() bool {
	return p.Checkpoint.Active != nil || p.Control != nil && !p.Control.Terminal()
}

// checkerRows lists the rows below scope under both prefixes, "" for all of
// them. The slot and byte limits hold for both together.
func (r *Runtime) checkerRows(scope string) (map[string][]byte, error) {
	rows, err := r.reports.ScanBounded(checkerObservationPrefix+scope, maxCheckerObservationSlots, maxCheckerObservationTotal)
	if err != nil {
		return nil, err
	}
	replicas, err := r.reports.ScanBounded(checkerReplicaPrefix+scope, maxCheckerObservationSlots, maxCheckerObservationTotal)
	if err != nil {
		return nil, err
	}
	maps.Copy(rows, replicas)
	total := 0
	for key, raw := range rows {
		total += len(key) + len(raw)
	}
	if len(rows) > maxCheckerObservationSlots || total > maxCheckerObservationTotal {
		return nil, checker.ErrContract
	}
	return rows, nil
}

// checkerRow reads the row of a check for one Task. A replica's row that still
// lies under the shared key is returned from there, if it is that replica's.
func (r *Runtime) checkerRow(d checker.Definition, task string) (string, []byte, error) {
	key := checkerRowKey(d, task)
	raw, err := r.reports.GetBounded(key, maxCheckerObservationBytes)
	shared := checkerObservationKey(d)
	if key == shared || !errors.Is(err, storage.ErrMissing) {
		return key, raw, err
	}
	old, oldErr := r.reports.GetBounded(shared, maxCheckerObservationBytes)
	if errors.Is(oldErr, storage.ErrMissing) {
		return key, nil, err
	}
	if oldErr != nil {
		return key, nil, oldErr
	}
	point, decodeErr := schema.Decode[checkerObservation](old)
	if decodeErr != nil {
		return key, nil, checker.ErrContract
	}
	if point.Task.Key != task {
		return key, nil, err
	}
	return shared, old, nil
}
