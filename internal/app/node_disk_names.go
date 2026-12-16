// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// diskNameTTL is how long a disk name's answer is reused: a root is opened on
// every volume step, and the records live in a database.
const diskNameTTL = 2 * time.Second

type diskNameAnswer struct {
	mount string
	until time.Time
}

// diskNames resolves "<name>:/path" storage roots (storage-disk-names). The
// name is a managed disk's partition or its bundle's name; the answer is the
// mount sfcd recorded for it, and only while that is a mount point now. The
// cluster stores the path as written, so a remount moves the root with it.
type diskNames struct {
	r  *Runtime
	mu sync.Mutex
	m  map[string]diskNameAnswer
}

func (r *Runtime) installDiskNames() {
	d := &diskNames{r: r, m: map[string]diskNameAnswer{}}
	nodestorage.SetDiskLookup(d.lookup)
}

func (d *diskNames) lookup(name string) (string, bool) {
	d.mu.Lock()
	if a, ok := d.m[name]; ok && time.Now().Before(a.until) {
		d.mu.Unlock()
		return a.mount, a.mount != ""
	}
	d.mu.Unlock()
	mount, reason := d.find(name)
	d.mu.Lock()
	if len(d.m) >= 256 {
		clear(d.m)
	}
	d.m[name] = diskNameAnswer{mount: mount, until: time.Now().Add(diskNameTTL)}
	d.mu.Unlock()
	// A wait point: logged once when entered (with the reason) and once when over.
	if mount == "" {
		logsub.WaitEnter(logsub.Volume, "storage disk "+name, "disk %q is %s", name, reason)
		return "", false
	}
	logsub.WaitExit(logsub.Volume, "storage disk "+name, "disk %q is mounted at %s", name, mount)
	return mount, true
}

func (d *diskNames) find(name string) (mount, reason string) {
	disks := d.r.nodeDisks
	if disks == nil {
		return "", "not known: this node has no managed disks"
	}
	records, err := disks.records()
	if err != nil {
		return "", "not known: the disk records cannot be read"
	}
	for _, rec := range records {
		if name == rec.Bundle || rec.Bundle == "" && name == rec.Part {
			if !nodestorage.IsMountPoint(rec.Path) {
				return "", "recorded at " + rec.Path + " but not mounted"
			}
			return rec.Path, ""
		}
	}
	return "", "not known: no managed disk or bundle has this name"
}
