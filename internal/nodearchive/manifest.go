// SPDX-License-Identifier: Apache-2.0

// Package nodearchive is the node-local archive and rollback of the 0.1.2.x to
// 0.2 move. `archive` copies what a 0.1.2.x node needs to come back (its
// state directory, config, unit files and debs) while its sfcd is stopped, and
// `rollback` puts it back. Both run without a daemon. The engine, systemd,
// dpkg and the mount table sit behind Host so the steps are tested with fakes.
package nodearchive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrArchive is every refusal of this package; the message names the cause.
var ErrArchive = errors.New("nodearchive")

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrArchive, fmt.Sprintf(format, a...))
}

// Entry is one archived file: its path below the archive's "files" directory,
// the size and mode, and the source's modification time, which Check compares
// with the live directory to tell whether the old sfcd ran after the archive.
type Entry struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Mode    uint32 `json:"mode"`
	UID     int    `json:"uid"`
	GID     int    `json:"gid"`
	ModNS   int64  `json:"modNs"`
	SHA256  string `json:"sha256"`
	Source  string `json:"source"`
	Control bool   `json:"control,omitempty"`
}

// Dir is an archived directory below the data directory, empty or not: its
// owner and mode come back with the restore.
type Dir struct {
	Path string `json:"path"` // absolute, the source path
	Mode uint32 `json:"mode"`
	UID  int    `json:"uid"`
	GID  int    `json:"gid"`
}

// Package is an installed or archived deb.
type Package struct {
	Name, Version string
}

// Deb is an archived deb: where it is below the archive and its digest.
type Deb struct {
	Package
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// StandbyHome is where a standby sfcd, the new cluster waiting beside the old
// one on this node, keeps itself: its own unit, node file and data directory.
// The archive does not copy them (they are the new cluster's); it records them
// so that a rollback stops the unit, sets its state aside and takes its unit and
// node file away together with the rest of 0.2.
type StandbyHome struct {
	Unit     string `json:"unit"`     // sfcd-new.service
	UnitFile string `json:"unitFile"` // /etc/systemd/system/sfcd-new.service
	NodeYAML string `json:"nodeYaml"`
	DataDir  string `json:"dataDir"`
}

// validate refuses a standby that shares anything with the node it is archived
// beside: a rollback that set aside the old cluster's own paths would destroy
// what it restores.
func (h StandbyHome) validate(oldData, oldYAML string) error {
	for _, p := range []string{h.UnitFile, h.NodeYAML, h.DataDir} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return refuse("the standby path %q is not a clean absolute path", p)
		}
	}
	switch {
	case h.Unit == "" || strings.ContainsAny(h.Unit, "/ ") || !strings.HasSuffix(h.Unit, ".service") || filepath.Base(h.UnitFile) != h.Unit:
		return refuse("the standby unit %q must be a unit name whose file is %s", h.Unit, h.UnitFile)
	case h.Unit == "sfcd.service" || h.Unit == "sfed.service" || h.Unit == "sfvd.service":
		return refuse("the standby unit %s is one of the old node's own", h.Unit)
	case h.NodeYAML == oldYAML:
		return refuse("the standby node file is the old node's")
	case h.DataDir == oldData || strings.HasPrefix(h.DataDir, oldData+"/") || strings.HasPrefix(oldData, h.DataDir+"/"):
		return refuse("the standby data directory %s overlaps the old node's %s", h.DataDir, oldData)
	}
	return nil
}

// exist refuses a standby whose three paths are not there: a name written
// wrong would otherwise be skipped by the rollback without a word. The data
// directory must also be a directory that is not its own filesystem.
func (h StandbyHome) exist(host Host) error {
	for _, p := range []struct{ what, path string }{{"unit file", h.UnitFile}, {"node file", h.NodeYAML}, {"data directory", h.DataDir}} {
		if _, err := os.Lstat(p.path); err != nil {
			return refuse("the standby %s %s cannot be read: %v", p.what, p.path, err)
		}
	}
	if mp, err := host.IsMountPoint(h.DataDir); err != nil || mp {
		return refuse("the standby data directory %s is its own filesystem or cannot be checked (%v); the rollback moves it aside by renaming it", h.DataDir, err)
	}
	return nil
}

// Manifest describes one archive. Control marks the files that carry the old
// daemon's committed state (Raft, FSM, installation record); they are
// compared by digest, every other file by size and modification time.
type Manifest struct {
	Schema       int    `json:"schema"`
	Node         string `json:"node"`
	Version      string `json:"version"`
	Taken        int64  `json:"taken"`
	DataDir      string `json:"dataDir"`
	NodeYAML     string `json:"nodeYaml"`
	EngineConfig string `json:"engine"`
	// Standby is the new cluster's own home on this node, when one waits here.
	Standby *StandbyHome `json:"standby,omitempty"`
	Units   []string     `json:"units"`
	Entries []Entry      `json:"entries"`
	Dirs    []Dir        `json:"dirs"`
	// Left lists the mount points below the data directory that were not
	// archived (another filesystem: remote volumes, tmpfs inputs).
	Left []string `json:"left,omitempty"`
	// Engine is the engine as it was when the archive was taken, after the
	// cluster apps were stopped. The rollback compares the engine with it by ID.
	Engine EngineState `json:"engineState"`
	Debs   []Deb       `json:"debs"`
	Bytes  int64       `json:"bytes"`
}

const (
	manifestName = "MANIFEST"
	filesDir     = "files"
	debsDir      = "debs"
	binDir       = "bin"
	stateDir     = "state"
	binName      = "sfcd"
)

// ReadManifest reads and checks the manifest of the archive in dir.
func ReadManifest(dir string) (Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return Manifest{}, refuse("the archive has no readable manifest: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Schema != 1 || m.Node == "" || m.DataDir == "" || m.NodeYAML == "" || len(m.Entries) == 0 {
		return Manifest{}, refuse("the archive's manifest is not a version 1 manifest with a node name")
	}
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if !filepath.IsLocal(e.Path) || seen[e.Path] || len(e.SHA256) != 64 {
			return Manifest{}, refuse("the manifest names a bad or repeated entry %q", e.Path)
		}
		seen[e.Path] = true
	}
	for _, d := range m.Debs {
		if !filepath.IsLocal(d.File) || len(d.SHA256) != 64 || d.Name == "" || d.Version == "" {
			return Manifest{}, refuse("the manifest names a bad deb %q", d.File)
		}
	}
	return m, nil
}

func writeManifest(dir string, m Manifest) error {
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	raw, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, manifestName), raw, 0o400)
}

// digest returns the SHA-256 of the file at path and its size.
func digest(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
