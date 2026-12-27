// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The record of the old cluster's TUN devices a node removed at the switch.
// The old sfcd makes them again from its journal; the record says what each
// held. A rollback keeps a copy with the archive.
const cutoverTunnelsFile = "cutover-tunnels.json"

// CutoverTunnel is one removed TUN device.
type CutoverTunnel struct {
	Name, Alias       string
	Addresses, Routes []string
}

// ReadCutoverTunnels returns the record of stateDir; no record is no error.
func ReadCutoverTunnels(stateDir string) ([]CutoverTunnel, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, cutoverTunnelsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []CutoverTunnel
	if err = json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("the record of removed TUNs in %s is damaged: %w", stateDir, err)
	}
	return out, nil
}

// RecordCutoverTunnel adds one device and returns once the record is on disk.
func RecordCutoverTunnel(stateDir string, t CutoverTunnel) error {
	all, err := ReadCutoverTunnels(stateDir)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(append(all, t))
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, cutoverTunnelsFile)
	if err = writeSynced(path+".tmp", raw); err != nil {
		return err
	}
	if err = os.Rename(path+".tmp", path); err != nil {
		return err
	}
	return syncDir(stateDir)
}

// keepCutoverTunnels copies the records into the archive and names each
// device in the rollback's output.
func keepCutoverTunnels(o RollbackOptions, m Manifest) error {
	var all []CutoverTunnel
	for _, dir := range dataDirs(m) {
		got, err := ReadCutoverTunnels(dir)
		if err != nil {
			fmt.Fprintf(o.Out, "%v\n", err)
			continue
		}
		all = append(all, got...)
	}
	if len(all) == 0 {
		return nil
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(o.Dir, stateDir, cutoverTunnelsFile), raw); err != nil {
		return err
	}
	for _, t := range all {
		fmt.Fprintf(o.Out, "the cutover removed TUN %s (addresses %v, routes %v); the old sfcd makes it again\n", t.Name, t.Addresses, t.Routes)
	}
	return nil
}
