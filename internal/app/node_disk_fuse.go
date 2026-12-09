// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/diskfs"
	"github.com/jay94ks/seafield/internal/nodedisks"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcimg"
	"golang.org/x/sys/unix"
)

// Fuse disk bundles (devel/design/node-disk-bundles.md §2-5):
// chunk files on mounted partitions, served by `sfcd diskfs serve` as one
// FUSE file, attached to a loop device that carries the ext4.

func newFuseID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// fuseSpec rebuilds the diskfs spec from the record: the chunk layout is
// fixed by the members' order and bytes.
func fuseSpec(rec nodedisks.BundleRecord) (diskfs.Spec, error) {
	spec := diskfs.Spec{Schema: 1, Bundle: rec.Name, Mode: rec.Mode}
	id, err := hex.DecodeString(rec.ID)
	if err != nil || len(id) != len(spec.ID) {
		return diskfs.Spec{}, errors.New("bundle " + rec.Name + " has no valid ID")
	}
	copy(spec.ID[:], id)
	copies := []uint8{}
	for _, m := range rec.Members {
		if !slices.Contains(copies, m.Copy) {
			copies = append(copies, m.Copy)
		}
	}
	slices.Sort(copies)
	for _, c := range copies {
		members := []diskfs.Member{}
		for _, m := range rec.Members {
			if m.Copy == c {
				members = append(members, diskfs.Member{Dir: m.Dir, Bytes: m.Bytes, Disk: m.Disk, Part: m.Part})
			}
		}
		spec.Copies = append(spec.Copies, diskfs.Layout(members))
	}
	if !spec.Valid() {
		return diskfs.Spec{}, errors.New("bundle " + rec.Name + " has no valid layout")
	}
	return spec, nil
}

func (d *nodeDiskRuntime) fuseSpecPath(name string) string {
	return filepath.Join(d.dir, "fuse", name+".json")
}

// startFuse makes sure rec's disk is served and on a loop device, and
// returns the loop device. A server that died under a loop device leaves
// that device unusable: the loop goes and both start again (the caller
// unmounted the ext4 first).
func (d *nodeDiskRuntime) startFuse(ctx context.Context, rec nodedisks.BundleRecord) (string, error) {
	spec, err := fuseSpec(rec)
	if err != nil {
		return "", err
	}
	loop := nodedisks.LoopFor(d.host.Sys, diskfs.DiskFile(rec.Name))
	if diskfs.Running(rec.Name, 0) && loop != "" {
		return loop, nil
	}
	if loop != "" && !diskfs.Running(rec.Name, 0) {
		if err := nodedisks.DetachLoop(loop); err != nil {
			return "", err
		}
		loop = ""
	}
	for _, m := range rec.Members {
		if m.Filling {
			if err := diskfs.MarkFill(spec, fuseCopyIndex(rec, m.Copy), m.Dir); err != nil {
				return "", err
			}
		}
	}
	raw, _ := json.Marshal(spec)
	path := d.fuseSpecPath(rec.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := diskfs.Start(ctx, rec.Name, path, exe); err != nil {
		return "", nodedisks.Refusal{Code: "io", Detail: err.Error()}
	}
	return nodedisks.AttachLoop(diskfs.DiskFile(rec.Name))
}

// stopFuse detaches the loop device, stops the server and, when remove is
// set, deletes the chunk files and the spec.
func (d *nodeDiskRuntime) stopFuse(rec nodedisks.BundleRecord, remove bool, gone []string) error {
	if loop := nodedisks.LoopFor(d.host.Sys, diskfs.DiskFile(rec.Name)); loop != "" {
		if err := nodedisks.DetachLoop(loop); err != nil {
			return err
		}
	}
	if err := diskfs.Stop(rec.Name); err != nil {
		return nodedisks.Refusal{Code: "in-use", Detail: err.Error()}
	}
	if !remove {
		return nil
	}
	if spec, err := fuseSpec(rec); err == nil {
		// A pulled member's chunks stay behind: its directory cannot be
		// reached, and the disk is formatted before it is used again.
		for i := range spec.Copies {
			spec.Copies[i] = slices.DeleteFunc(spec.Copies[i], func(c diskfs.ChunkSpec) bool { return slices.Contains(gone, c.Dir) })
		}
		if err := diskfs.Remove(spec); err != nil {
			return nodedisks.Refusal{Code: "io", Detail: err.Error()}
		}
	}
	_ = os.Remove(d.fuseSpecPath(rec.Name))
	_ = os.Remove(diskfs.StatusFile(rec.Name))
	_ = os.Remove(diskfs.MountDir(rec.Name))
	_ = os.Remove(filepath.Dir(diskfs.MountDir(rec.Name)))
	return nil
}

// replaceFuseMember swaps one partition of a running fuse mirror: the new
// chunks are made, their fill marks are written, the record changes, and
// the server takes the new layout (reloadFuse). A crash before the record
// leaves the old layout, which is still whole; one after it leaves the new
// layout with its marks, and the next check reloads the server.
func (d *nodeDiskRuntime) replaceFuseMember(ctx context.Context, j *nodeDiskJournal, op control.NodeDiskOp, plan nodedisks.BundlePlan, step func(string, map[string][]byte) error) error {
	if plan.Rejoin {
		if err := step("rejoin", nil); err != nil {
			return err
		}
		if err := diskfs.Reload(ctx, op.Bundle); err != nil {
			return nodedisks.Refusal{Code: "io", Detail: err.Error()}
		}
		j.Result.Disk, j.Result.Part = op.New.Disk, op.New.Part
		return nil
	}
	rec := *plan.Record
	rec.Members = slices.Clone(rec.Members)
	m := plan.Fuse[0]
	var old nodedisks.BundleMemberRecord
	for i := range rec.Members {
		if rec.Members[i].UUID == op.Old.UUID {
			old, rec.Members[i] = rec.Members[i], m
		}
	}
	if old.UUID == "" {
		return nodedisks.Refusal{Code: "changed", Detail: "the member " + op.Old.Part + " is not in bundle " + op.Bundle}
	}
	next, err := fuseSpec(rec)
	if err != nil {
		return err
	}
	if err := step("members", nil); err != nil {
		return err
	}
	if err := diskfs.CreateSome(next, rec.Allocation == "grow", func(n int, c diskfs.ChunkSpec) bool { return c.Dir == m.Dir && c.Part == m.Part }); err != nil {
		code := "io"
		if errors.Is(err, unix.ENOSPC) {
			code = "too-small"
		}
		return nodedisks.Refusal{Code: code, Detail: err.Error()}
	}
	// The fill marks go to disk before any layout holding the new chunks
	// can be opened: from here on the record names the new member, and
	// whichever layout a server opens after a crash is safe. A server that
	// keeps running the old layout gets the new one at the next check
	// (reloadFuse), and Filling makes the marks be written again before a
	// start until the copy is whole.
	if err := diskfs.MarkFill(next, fuseCopyIndex(rec, m.Copy), m.Dir); err != nil {
		removeMemberDir(m.Dir, rec.Name)
		return nodedisks.Refusal{Code: "io", Detail: err.Error()}
	}
	for i := range rec.Members {
		if rec.Members[i].UUID == m.UUID {
			rec.Members[i].Filling = true
		}
	}
	rec.Retired = append(slices.Clone(rec.Retired), old.Dir)
	if err := step("replace", map[string][]byte{"bundle/" + rec.Name: diskJSON(rec)}); err != nil {
		removeMemberDir(m.Dir, rec.Name)
		return err
	}
	if err := d.reloadFuse(ctx, &rec); err != nil {
		return nodedisks.Refusal{Code: "io", Detail: "the new member is recorded and the server takes it at the next check: " + err.Error()}
	}
	j.Result.Disk = m.Disk
	return nil
}

// fuseCopyIndex is the index in fuseSpec's copies of mirror copy number n.
func fuseCopyIndex(rec nodedisks.BundleRecord, n uint8) int {
	copies := []uint8{}
	for _, m := range rec.Members {
		if !slices.Contains(copies, m.Copy) {
			copies = append(copies, m.Copy)
		}
	}
	slices.Sort(copies)
	return slices.Index(copies, n)
}

// reloadFuse brings a running server to the record's layout (a replaced
// member), then drops retired member directories. It saves rec when it
// changed it.
func (d *nodeDiskRuntime) reloadFuse(ctx context.Context, rec *nodedisks.BundleRecord) error {
	spec, err := fuseSpec(*rec)
	if err != nil {
		return err
	}
	status, ok := diskfs.ReadStatus(rec.Name)
	if !ok {
		return errors.New("the bundle's server is not running")
	}
	if status.Spec != diskfs.SpecDigest(spec) {
		raw, _ := json.Marshal(spec)
		path := d.fuseSpecPath(rec.Name)
		if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
			return err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return err
		}
		if err := diskfs.Reload(ctx, rec.Name); err != nil {
			return err
		}
		if status, ok = diskfs.ReadStatus(rec.Name); !ok || status.Spec != diskfs.SpecDigest(spec) {
			return errors.New("the server did not take the recorded layout")
		}
	}
	changed := false
	for _, dir := range rec.Retired {
		removeMemberDir(dir, rec.Name)
		changed = true
	}
	rec.Retired = nil
	if status.State == "ok" {
		for i := range rec.Members {
			changed = changed || rec.Members[i].Filling
			rec.Members[i].Filling = false
		}
	}
	if changed {
		return d.db.Write(map[string][]byte{"bundle/" + rec.Name: diskJSON(*rec)})
	}
	return nil
}

// removeMemberDir deletes a member's chunk directory, which holds only
// that bundle's chunks and sync marks (one member per partition).
func removeMemberDir(dir, bundle string) {
	if filepath.Base(dir) == bundle && filepath.Base(filepath.Dir(dir)) == ".sfc-disks" {
		_ = os.RemoveAll(dir)
	}
}

// fuseBundles reads the state of the recorded fuse bundles from each
// server's status.json and the inventory.
func fuseBundles(records []nodedisks.BundleRecord, devices observability.Devices) []observability.BlockBundle {
	out := []observability.BlockBundle{}
	for _, r := range records {
		if r.Backend != "fuse" {
			continue
		}
		b := observability.BlockBundle{Name: r.Name, Backend: r.Backend, Mode: r.Mode, State: "missing"}
		for _, disk := range devices.Disks {
			if disk.Kind == "bundle" && disk.Bundle == r.Name {
				b.Device, b.Size = disk.Name, disk.Size
			}
		}
		status, ok := diskfs.ReadStatus(r.Name)
		running := ok && diskfs.Running(r.Name, 0)
		if running {
			b.State, b.SyncPercent = status.State, status.SyncPercent
			if b.Size == 0 {
				b.Size = status.Size
			}
		}
		if !slices.Contains(observability.BundleStates, b.State) {
			b.State = "missing"
		}
		for _, m := range r.Members {
			member := observability.BundleMember{Disk: m.Disk, Part: m.Part, Serial: m.Serial, WWN: m.WWN, Size: m.Bytes, State: "missing"}
			if running {
				n := int(m.Copy)
				if n == 0 {
					n = 1
				}
				for _, c := range status.Copies {
					if c.Copy == n && slices.Contains(observability.BundleMemberStates, c.State) {
						member.State = c.State
					}
				}
			}
			if st, err := os.Stat(m.Dir); err != nil || !st.IsDir() {
				member.State = "missing"
			}
			if !fuseMemberNames(&member, m, devices) && m.UUID != "" && len(devices.Disks) > 0 {
				// Its disk is gone; the server notices only on the next
				// read or write of that copy.
				member.State = "missing"
				if b.State == "ok" || b.State == "syncing" {
					b.State = "degraded"
				}
			}
			if r.Allocation == "grow" && member.State != "missing" {
				member.Pending, member.SpaceLow = growPending(r, m, devices)
			}
			b.Members = append(b.Members, member)
		}
		out = append(out, b)
	}
	return out
}

// fuseMemberNames shows a member under the names its partition (by UUID)
// has now, or flags that its recorded name belongs to another disk.
// It says whether the partition is there.
func fuseMemberNames(member *observability.BundleMember, m nodedisks.BundleMemberRecord, devices observability.Devices) bool {
	for _, d := range devices.Disks {
		for _, p := range d.Parts {
			if m.UUID != "" && p.UUID == m.UUID {
				member.Disk, member.Part = d.Name, p.Name
				return true
			}
		}
	}
	for _, d := range devices.Disks {
		if d.Name == m.Disk {
			member.NameReused = true
		}
	}
	return false
}

// growPending is how many bytes member m of grow bundle r has still to
// take from its partition, and whether that partition's free space is less.
// A grow chunk file is its header and map, then one region per region
// written, so its size says how much is allocated.
func growPending(r nodedisks.BundleRecord, m nodedisks.BundleMemberRecord, devices observability.Devices) (uint64, bool) {
	spec, err := fuseSpec(r)
	if err != nil {
		return 0, false
	}
	pending := uint64(0)
	for _, chunks := range spec.Copies {
		for _, c := range chunks {
			if c.Dir != m.Dir || c.Part != m.Part {
				continue
			}
			used := int64(0)
			if st, err := os.Stat(filepath.Join(c.Dir, c.File)); err == nil {
				used = max(0, st.Size()-sfcimg.Header{Grow: true, Length: c.Length}.DataOffset())
			}
			pending += c.Length - min(c.Length, uint64(used))
		}
	}
	for _, d := range devices.Disks {
		for _, p := range d.Parts {
			if p.UUID == m.UUID && p.Space != nil {
				return pending, pending > p.Space.Available
			}
		}
	}
	return pending, false
}

// detachMount lazily unmounts a broken mount (its fuse server died).
func detachMount(path string) { _ = unix.Unmount(path, unix.MNT_DETACH) }

// goneFuseDirs lists the chunk directories of rec's members whose partition
// is not in inventory, or whose mount is one a pulled disk left (DeadMount).
func goneFuseDirs(rec nodedisks.BundleRecord, records []nodedisks.Record, inventory observability.Devices) []string {
	gone := []string{}
	for _, m := range rec.Members {
		present := false
		for _, dk := range inventory.Disks {
			for _, p := range dk.Parts {
				present = present || m.UUID != "" && p.UUID == m.UUID
			}
		}
		for _, r := range records {
			if r.UUID == m.UUID && nodedisks.DeadMount(r.Path, inventory) {
				present = false
			}
		}
		if !present {
			gone = append(gone, m.Dir)
		}
	}
	return gone
}
