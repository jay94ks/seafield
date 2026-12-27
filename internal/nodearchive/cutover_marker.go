// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The cutover marker is a node-local file in a standby sfcd's state directory.
// Its content says where the cutover is: "open" while the cluster is a standby,
// "switched" from the first start without standby until `sfcd cutover close`
// removes the file. Only an "open" directory is ever emptied.
const (
	CutoverMarker   = "cutover-open"
	CutoverOpen     = "open"
	CutoverSwitched = "switched"
)

// ErrSwitched says the cluster has been in service since the switch.
var ErrSwitched = errors.New("this cluster has been in service since the switch")

// WriteCutoverOpen writes the marker as a standby sfcd starts. A marker that
// already says "switched" is left as it is: a cluster in service does not go
// back to open because standby came back into its node file.
func WriteCutoverOpen(stateDir string) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	switch got, err := ReadCutover(stateDir); {
	case err == nil && got != CutoverOpen:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return writeMarker(filepath.Join(stateDir, CutoverMarker), CutoverOpen)
}

// SwitchCutover marks an open cutover as switched at the first start without
// standby, written and synced before any held step starts. No marker, or one
// that is switched already, is left alone. An error stops the start.
func SwitchCutover(stateDir string) error {
	got, err := ReadCutover(stateDir)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && got == CutoverSwitched:
		return nil
	case err != nil:
		return fmt.Errorf("the cutover marker of %s cannot be read, so the switch cannot be recorded: %w", stateDir, err)
	}
	if err := writeMarker(filepath.Join(stateDir, CutoverMarker), CutoverSwitched); err != nil {
		return fmt.Errorf("the switch out of standby cannot be recorded in %s: %w", stateDir, err)
	}
	return nil
}

// ReadCutover is the marker's content without its line end.
func ReadCutover(stateDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, CutoverMarker))
	return strings.TrimSpace(string(raw)), err
}

func writeMarker(path, content string) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(content + "\n"); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
