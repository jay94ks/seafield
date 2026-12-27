// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// The record of the containers a node stopped because the cluster that made
// them is being replaced. Each entry is on disk before the stop, so whatever
// stops the node afterwards, a rollback knows which containers to start again
// (their IDs go to WriteStoppedList in the restored state directory).

const cutoverStopsFile = "cutover-stopped.json"

// CutoverStop is one container stopped for the cutover.
type CutoverStop struct {
	ID  string // engine container ID
	Key string // org.sfc.key
	At  int64  // unix time of the first stop
}

type cutoverStops struct {
	Schema int
	Stops  []CutoverStop
}

// ReadCutoverStops returns the containers recorded in stateDir, oldest first.
// No record is no error; a damaged one is.
func ReadCutoverStops(stateDir string) ([]CutoverStop, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, cutoverStopsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v cutoverStops
	if err = json.Unmarshal(raw, &v); err != nil || v.Schema != 1 {
		return nil, ErrOwnership
	}
	return v.Stops, nil
}

// RecordCutoverStop adds one container to the record and returns only after
// the record is durable.
func RecordCutoverStop(stateDir, id, key string) error {
	stops, err := ReadCutoverStops(stateDir)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(stops, func(s CutoverStop) bool { return s.ID == id }) {
		return nil
	}
	raw, err := json.Marshal(cutoverStops{Schema: 1, Stops: append(stops, CutoverStop{ID: id, Key: key, At: time.Now().Unix()})})
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, cutoverStopsFile)
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(path+".tmp", path); err != nil {
		return err
	}
	dir, err := os.Open(stateDir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
