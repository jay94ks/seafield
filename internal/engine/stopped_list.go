// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// stoppedListFile is where sfcd engine-stop leaves the IDs of the sfcd-made
// containers it stopped through the engine API. Their die events carry no
// seafield.stopped-by (only the engine's own shutdown or restore marks
// them), so the daemon reads this file once when the engine is back and adds
// the IDs to its engine-stopped list, then removes it. Node-local only.
const stoppedListFile = "engine-stopped.json"

// maxStoppedList bounds the file like the daemon's own list.
const maxStoppedList = 256

var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type stoppedList struct {
	Schema int
	Native []string
}

// WriteStoppedList adds ids to the list in stateDir. A list engine-stop left
// before the daemon read it is kept, so two engine-stops in a row lose none.
func WriteStoppedList(stateDir string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	path := filepath.Join(stateDir, stoppedListFile)
	old, err := readStoppedList(path)
	if err != nil {
		old = nil // a damaged list is replaced, never trusted
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range append(old, ids...) {
		if containerIDPattern.MatchString(id) && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) > maxStoppedList {
		out = out[len(out)-maxStoppedList:]
	}
	raw, err := json.Marshal(stoppedList{Schema: 1, Native: out})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// TakeStoppedList returns the IDs engine-stop left in stateDir. The caller
// removes the file with DropStoppedList after it has kept them, so the next
// engine-stop starts a new list.
func TakeStoppedList(stateDir string) ([]string, error) {
	ids, err := readStoppedList(filepath.Join(stateDir, stoppedListFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return ids, err
}

// DropStoppedList removes the list TakeStoppedList read.
func DropStoppedList(stateDir string) error {
	err := os.Remove(filepath.Join(stateDir, stoppedListFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func readStoppedList(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) > 128*maxStoppedList {
		return nil, errors.New("engine-stopped list too large")
	}
	var l stoppedList
	if err = json.Unmarshal(raw, &l); err != nil {
		return nil, err
	}
	if l.Schema != 1 || len(l.Native) > maxStoppedList {
		return nil, errors.New("engine-stopped list: unknown schema or too long")
	}
	out := make([]string, 0, len(l.Native))
	for _, id := range l.Native {
		if containerIDPattern.MatchString(id) {
			out = append(out, id)
		}
	}
	return out, nil
}
