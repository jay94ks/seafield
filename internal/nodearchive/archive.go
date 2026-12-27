// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Options of Archive.
type Options struct {
	Host     Host
	Root     string // parent of the archive directory, e.g. /var/lib/sfc-archive
	Node     string // this node's name, kept to name this node in messages
	NodeYAML string // /etc/sfc/node.yaml
	DataDir  string // the node's state directory (node.yaml data)
	Engine   string // /etc/sfe/daemon.json
	// Standby names the new cluster's unit, node file and data directory when
	// a standby sfcd waits beside this node's; the rollback takes them away.
	Standby  *StandbyHome
	Units    []string // unit files to keep
	Self     string   // the running binary, kept as bin/sfcd
	DebDir   string   // where the installed packages' debs are
	Packages []string // package names to archive when installed
	// StopApps stops the cluster apps (the web) through the engine; without
	// it a running one refuses the archive: it keeps writing below the data
	// directory and the copy would be torn.
	StopApps bool
	Now      func() time.Time
	// Dry makes Archive print the plan and write nothing.
	Dry bool
	Out io.Writer
}

// controlFile says whether a path below the data directory carries the old
// daemon's committed state.
func controlFile(rel string) bool {
	return rel == "installation.db" || strings.HasPrefix(rel, "control/") && (strings.HasSuffix(rel, "raft.db") || strings.HasSuffix(rel, "fsm.db"))
}

type tree struct {
	files []string
	dirs  []string
	left  []string // mount points not entered
}

// scan lists the regular files and the directories below dir that are on
// dir's own filesystem. Another filesystem mounted below it is not entered and
// is listed in left. A symbolic link refuses (it could point out of the tree
// and would not restore the same). Sockets and other special files are left out.
func scan(dir string) (tree, error) {
	var t tree
	root, err := os.Lstat(dir)
	if err != nil {
		return t, refuse("%s cannot be read: %v", dir, err)
	}
	_, _, rootDev := ownerOf(root)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch ty := d.Type(); {
		case ty.IsDir():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if _, _, dev := ownerOf(fi); dev != rootDev {
				t.left = append(t.left, p)
				return fs.SkipDir
			}
			t.dirs = append(t.dirs, p)
		case ty&fs.ModeSymlink != 0:
			return refuse("%s is a symbolic link; the archive does not follow links", p)
		case ty.IsRegular():
			t.files = append(t.files, p)
		}
		return nil
	})
	return t, err
}

// Archive takes the archive of this node and returns its directory. The old
// sfcd must be stopped and so must the cluster apps: a database copied while
// it is written can be torn, and the archive is the old daemon's last state.
func Archive(o Options) (string, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Node == "" {
		return "", refuse("the node has no name; node.yaml must load to take an archive")
	}
	if o.Standby != nil {
		// First of all: before anything is stopped or written.
		if err := o.Standby.validate(o.DataDir, o.NodeYAML); err != nil {
			return "", err
		}
		if err := o.Standby.exist(o.Host); err != nil {
			return "", err
		}
	}
	if mp, err := o.Host.IsMountPoint(o.DataDir); err != nil || mp {
		return "", refuse("this node cannot be rolled back this way: %s is its own filesystem (%v); the rollback moves the data directory aside by renaming it", o.DataDir, err)
	}
	if on, err := o.Host.Active("sfcd.service"); err != nil || on {
		return "", refuse("sfcd.service is running or its state is unknown (%v); stop it first, the archive is its last state", err)
	}
	apps, err := o.Host.RunningClusterApps()
	if err != nil {
		return "", refuse("the running cluster apps cannot be listed: %v", err)
	}
	if len(apps) > 0 && !o.Dry {
		if !o.StopApps {
			return "", refuse("cluster app %s is running and writes below %s; stop it, or run with --stop-cluster-apps", strings.Join(apps, ", "), o.DataDir)
		}
		if err := o.Host.StopClusterApps(); err != nil {
			return "", refuse("the cluster apps cannot be stopped: %v", err)
		}
	}
	if len(apps) > 0 && o.Dry {
		fmt.Fprintf(o.Out, "cluster app %s is running: the archive would stop it (--stop-cluster-apps) or refuse\n", strings.Join(apps, ", "))
	}
	var eng EngineState
	if !o.Dry {
		// After the cluster apps are stopped: the engine as the rollback must find it.
		if eng, err = o.Host.EngineState(); err != nil {
			return "", refuse("the engine cannot be read: %v", err)
		}
	}
	t, err := scan(o.DataDir)
	if err != nil {
		return "", err
	}
	type source struct{ path, rel string }
	var src []source
	for _, p := range t.files {
		rel, _ := filepath.Rel(o.DataDir, p)
		src = append(src, source{p, filepath.Join("data", rel)})
	}
	for _, p := range append([]string{o.NodeYAML, o.Engine}, o.Units...) {
		if _, err := os.Stat(p); err != nil {
			return "", refuse("%s cannot be read: %v", p, err)
		}
		src = append(src, source{p, filepath.Join("etc", strings.TrimPrefix(p, "/"))})
	}
	var total int64
	perDir := map[string]int64{}
	for _, s := range src {
		st, err := os.Stat(s.path)
		if err != nil {
			return "", refuse("%s cannot be read: %v", s.path, err)
		}
		total += st.Size()
		top, _, _ := strings.Cut(strings.TrimPrefix(s.rel, "data/"), "/")
		perDir[top] += st.Size()
	}
	debs, version, err := findDebs(o)
	if err != nil {
		return "", err
	}
	for _, d := range debs {
		total += d.Size
	}
	if st, err := os.Stat(o.Self); err == nil {
		total += st.Size()
	}
	names := make([]string, 0, len(perDir))
	for k := range perDir {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		fmt.Fprintf(o.Out, "  %-32s %d bytes\n", k, perDir[k])
	}
	for _, l := range t.left {
		fmt.Fprintf(o.Out, "left out (another filesystem): %s\n", l)
	}
	need := total + total/10
	free, err := o.Host.Free(o.Root)
	if err != nil {
		return "", refuse("free space of %s is unknown: %v", o.Root, err)
	}
	fmt.Fprintf(o.Out, "total %d bytes, %d debs, free %d bytes\n", total, len(debs), free)
	if free < uint64(need) {
		return "", refuse("the archive needs %d bytes (with a tenth spare) and %s has %d free", need, o.Root, free)
	}
	if o.Dry {
		return "", nil
	}
	name := fmt.Sprintf("%s-%s", version, o.Now().UTC().Format("20060102T150405Z"))
	dir := filepath.Join(o.Root, name)
	partial := dir + ".partial"
	if err := os.MkdirAll(o.Root, 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(partial, 0o700); err != nil {
		return "", refuse("the archive directory %s cannot be created: %v", partial, err)
	}
	m := Manifest{Standby: o.Standby, Schema: 1, Node: o.Node, Version: version, Taken: o.Now().Unix(), DataDir: o.DataDir, NodeYAML: o.NodeYAML, EngineConfig: o.Engine, Units: o.Units, Left: t.left, Engine: eng}
	for _, d := range t.dirs {
		fi, err := os.Stat(d)
		if err != nil {
			return "", refuse("%s cannot be read: %v", d, err)
		}
		uid, gid, _ := ownerOf(fi)
		m.Dirs = append(m.Dirs, Dir{Path: d, Mode: uint32(fi.Mode().Perm()), UID: uid, GID: gid})
	}
	for _, s := range src {
		e, err := copyIn(s.path, filepath.Join(partial, filesDir, s.rel), s.rel)
		if err != nil {
			return "", err
		}
		e.Source = s.path
		e.Control = strings.HasPrefix(s.rel, "data/") && controlFile(strings.TrimPrefix(s.rel, "data/"))
		m.Entries = append(m.Entries, e)
		m.Bytes += e.Size
	}
	for _, d := range debs {
		if _, err := copyIn(filepath.Join(o.DebDir, d.File), filepath.Join(partial, debsDir, d.File), ""); err != nil {
			return "", err
		}
		m.Debs = append(m.Debs, d)
		m.Bytes += d.Size
	}
	e, err := copyIn(o.Self, filepath.Join(partial, binDir, binName), "")
	if err != nil {
		return "", err
	}
	m.Bytes += e.Size
	if err := os.Chmod(filepath.Join(partial, binDir, binName), 0o500); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(partial, stateDir), 0o700); err != nil {
		return "", err
	}
	if err := writeManifest(partial, m); err != nil {
		return "", err
	}
	// Read-only from here on; only state/ takes markers.
	for _, sub := range []string{filesDir, debsDir, binDir} {
		_ = filepath.WalkDir(filepath.Join(partial, sub), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if sub == binDir {
					return os.Chmod(p, 0o500)
				}
				return os.Chmod(p, 0o400)
			}
			return nil
		})
	}
	// A directory without a manifest, or one named .partial, is never an archive.
	if err := os.Rename(partial, dir); err != nil {
		return "", err
	}
	if err := syncDir(o.Root); err != nil {
		return "", err
	}
	return dir, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// copyIn copies src to dst (private, parents created) and returns its entry.
func copyIn(src, dst, rel string) (Entry, error) {
	st, err := os.Stat(src)
	if err != nil {
		return Entry{}, refuse("%s cannot be read: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return Entry{}, err
	}
	in, err := os.Open(src)
	if err != nil {
		return Entry{}, refuse("%s cannot be read: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Entry{}, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return Entry{}, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return Entry{}, err
	}
	if err := out.Close(); err != nil {
		return Entry{}, err
	}
	sum, n, err := digest(dst)
	if err != nil {
		return Entry{}, err
	}
	if n != st.Size() {
		return Entry{}, refuse("%s changed while it was copied", src)
	}
	uid, gid, _ := ownerOf(st)
	return Entry{Path: rel, Size: n, Mode: uint32(st.Mode().Perm()), UID: uid, GID: gid, ModNS: st.ModTime().UnixNano(), SHA256: sum}, nil
}

// findDebs matches each installed package of o.Packages with its deb in
// o.DebDir by the version dpkg-deb reads out of the file, and returns the
// installed version of sfcd, which names the archive. A package without a deb
// of the installed version refuses the archive.
func findDebs(o Options) ([]Deb, string, error) {
	installed, err := o.Host.Installed()
	if err != nil {
		return nil, "", refuse("the installed packages cannot be listed: %v", err)
	}
	version := ""
	for _, p := range installed {
		if p.Name == "sfcd" {
			version = p.Version
		}
	}
	if version == "" {
		return nil, "", refuse("sfcd is not an installed package; there is nothing to roll back to")
	}
	files, err := filepath.Glob(filepath.Join(o.DebDir, "*.deb"))
	if err != nil {
		return nil, "", err
	}
	var out []Deb
	for _, want := range o.Packages {
		i := slices.IndexFunc(installed, func(p Package) bool { return p.Name == want })
		if i < 0 {
			continue
		}
		var found *Deb
		for _, f := range files {
			info, err := o.Host.DebInfo(f)
			if err != nil || info != installed[i] {
				continue
			}
			sum, n, err := digest(f)
			if err != nil {
				return nil, "", refuse("%s cannot be read: %v", f, err)
			}
			found = &Deb{Package: info, File: filepath.Base(f), SHA256: sum, Size: n}
			break
		}
		if found == nil {
			return nil, "", refuse("no deb of %s %s in %s", want, installed[i].Version, o.DebDir)
		}
		out = append(out, *found)
	}
	return out, version, nil
}

// Latest is the newest archive below root by the time it was taken, skipping
// anything without a readable manifest (a .partial directory included).
func Latest(root string) (string, error) {
	dirs, err := filepath.Glob(filepath.Join(root, "*"))
	if err != nil {
		return "", err
	}
	best, at := "", int64(-1)
	for _, d := range dirs {
		if strings.HasSuffix(d, ".partial") {
			continue
		}
		if m, err := ReadManifest(d); err == nil && m.Taken > at {
			best, at = d, m.Taken
		}
	}
	if best == "" {
		return "", refuse("no archive below %s", root)
	}
	return best, nil
}
