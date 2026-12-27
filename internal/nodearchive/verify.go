// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"os"
	"path/filepath"
	"strings"
)

// Verify checks every file of the archive in dir against its manifest: the
// copies, the debs and the rollback binary. It touches nothing. The first
// mismatch refuses, naming the file.
func Verify(dir string) (Manifest, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return Manifest{}, err
	}
	for _, e := range m.Entries {
		if err := sameFile(filepath.Join(dir, filesDir, e.Path), e.SHA256, e.Size); err != nil {
			return Manifest{}, err
		}
	}
	for _, d := range m.Debs {
		if err := sameFile(filepath.Join(dir, debsDir, d.File), d.SHA256, d.Size); err != nil {
			return Manifest{}, err
		}
	}
	if st, err := os.Stat(filepath.Join(dir, binDir, binName)); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return Manifest{}, refuse("the archive has no rollback binary")
	}
	return m, nil
}

func sameFile(path, sum string, size int64) error {
	got, n, err := digest(path)
	if err != nil {
		return refuse("%s is missing or unreadable: %v", path, err)
	}
	if n != size || got != sum {
		return refuse("%s differs from the manifest", path)
	}
	return nil
}

// CheckLive says whether the live data directory is still the one the archive
// took: the old sfcd has not run since. The control files (Raft, FSM and the
// installation record) are compared by digest, every other file by size and
// modification time, and a file that is new or gone refuses too. A voter
// that returns from an older copy forgets votes and entries it acknowledged,
// so an archive that fails this check must be taken again.
func CheckLive(dir string) error {
	m, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	want := map[string]Entry{}
	for _, e := range m.Entries {
		if strings.HasPrefix(e.Path, "data/") {
			want[e.Source] = e
		}
	}
	t, err := scan(m.DataDir)
	if err != nil {
		return err
	}
	for _, p := range t.files {
		e, ok := want[p]
		if !ok {
			return refuse("%s is new since the archive; take the archive again", p)
		}
		st, err := os.Stat(p)
		if err != nil {
			return refuse("%s cannot be read: %v", p, err)
		}
		if st.Size() != e.Size || st.ModTime().UnixNano() != e.ModNS {
			return refuse("%s changed since the archive; take the archive again", p)
		}
		if e.Control {
			if sum, _, err := digest(p); err != nil || sum != e.SHA256 {
				return refuse("%s differs from the archived state (the old sfcd ran after the archive); take it again", p)
			}
		}
		delete(want, p)
	}
	for p := range want {
		return refuse("%s is gone since the archive; take the archive again", p)
	}
	return nil
}
