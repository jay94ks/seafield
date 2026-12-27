//go:build linux

// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"golang.org/x/sys/unix"
)

// ErrSecondCopy: another device carries the same file system as the disk at
// the registered path (a copy made block by block), so the two cannot be told
// apart and neither is taken.
var ErrSecondCopy = errors.New("two devices carry this file system (a copied disk?): unplug one of them")

// SameDisk reports, on the node that holds the directory, that current is the
// registered directory original. Within one boot a disk that was mounted
// again has another mount id and device number; it is the same disk when its
// data is (SameData) and no second device carries its file system. The
// stored-against-stored rule stays MatchesOriginal.
func SameDisk(current, original Directory) error {
	if current.MatchesOriginal(original) {
		return nil
	}
	if !current.SameData(original) || current.Boot == original.Boot && current.Namespace != original.Namespace {
		return ErrStorage
	}
	return copies.check(current, original)
}

const (
	copyWait    = 200 * time.Millisecond // what a caller holding a lock waits
	copyRead    = 3 * time.Second        // one device's superblock
	copyRetry   = 5 * time.Second        // a refusal is looked at again after this
	sysBlockDir = "/sys/class/block"
)

type copyKey struct {
	uuid         [16]byte
	major, minor uint32
	mount        uint64
	devices      string // blockDevices: a disk plugged in later is read too
}

// blockDevices names the block devices there are now, with their sizes. It
// reads sysfs only, so it never touches a disk.
func blockDevices() string {
	entries, err := os.ReadDir(sysBlockDir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		size, _ := os.ReadFile(filepath.Join(sysBlockDir, e.Name(), "size"))
		fmt.Fprintf(&b, "%s=%s;", e.Name(), strings.TrimSpace(string(size)))
	}
	return b.String()
}

type copyResult struct {
	done chan struct{}
	err  error
	at   time.Time
}

// copyChecks looks for a second copy once per mount and set of devices,
// outside its callers.
type copyChecks struct {
	mu      sync.Mutex
	rows    map[copyKey]*copyResult
	scan    func(current, original Directory) error
	devices func() string
}

var copies = &copyChecks{scan: scanCopies, devices: blockDevices}

func (c *copyChecks) check(current, original Directory) error {
	k := copyKey{current.UUID, current.DeviceMajor, current.DeviceMinor, current.MountID, c.devices()}
	c.mu.Lock()
	if c.rows == nil {
		c.rows = map[copyKey]*copyResult{}
	}
	r := c.rows[k]
	if r != nil {
		select {
		case <-r.done:
			if r.err != nil && time.Since(r.at) > copyRetry {
				r = nil
			}
		default:
		}
	}
	if r == nil {
		// Answers for an older set of devices are not asked for again.
		for old := range c.rows {
			if old.devices != k.devices {
				delete(c.rows, old)
			}
		}
		r = &copyResult{done: make(chan struct{})}
		c.rows[k] = r
		go func() {
			r.err, r.at = c.scan(current, original), time.Now()
			close(r.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-r.done:
		return r.err
	case <-time.After(copyWait):
		return fmt.Errorf("%w: still looking for a second copy of the disk", ErrStorage)
	}
}

// scanCopies reads the ext4 superblock of every other block device. A device
// that is part of another one (RAID member, LVM, dm) is not a second copy.
func scanCopies(current, original Directory) error {
	entries, err := os.ReadDir(sysBlockDir)
	if err != nil {
		return errors.Join(ErrStorage, err)
	}
	own := deviceNumber(current.DeviceMajor, current.DeviceMinor)
	old := deviceNumber(original.DeviceMajor, original.DeviceMinor)
	for _, e := range entries {
		name := e.Name()
		if held, err := os.ReadDir(filepath.Join(sysBlockDir, name, "holders")); err == nil && len(held) > 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(sysBlockDir, name, "dev"))
		number := strings.TrimSpace(string(raw))
		if err != nil || number == own {
			continue
		}
		if size, err := os.ReadFile(filepath.Join(sysBlockDir, name, "size")); err != nil || strings.TrimSpace(string(size)) == "0" {
			continue
		}
		path := "/dev/" + strings.ReplaceAll(name, "!", "/")
		uuid, ext4, err := superblocks.get(path)
		if err != nil {
			logsub.Warnf(logsub.Volume, "looking for a copy of a remounted disk: %s cannot be read: %v", path, err)
			if number == old && deviceMounted(number) {
				return fmt.Errorf("%w: %s, where the disk was before, is still mounted and cannot be read", ErrStorage, path)
			}
			continue
		}
		if ext4 && uuid == current.UUID {
			return fmt.Errorf("%w: %w (%s and device %s)", ErrStorage, ErrSecondCopy, path, own)
		}
	}
	return nil
}

func deviceNumber(major, minor uint32) string {
	return strconv.FormatUint(uint64(major), 10) + ":" + strconv.FormatUint(uint64(minor), 10)
}

func deviceMounted(number string) bool {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) > 2 && f[2] == number {
			return true
		}
	}
	return false
}

// deviceReads keeps at most one read of a device outstanding. A read stuck in
// the kernel holds its thread until it returns, so another is not started
// beside it.
type deviceReads struct {
	mu   sync.Mutex
	busy map[string]bool
	read func(path string) (uuid [16]byte, ext bool, err error)
	wait time.Duration
}

var superblocks = &deviceReads{read: readSuperblock, wait: copyRead}

var errReadNotDone = errors.New("the read did not finish")

func (d *deviceReads) get(path string) (uuid [16]byte, ext bool, err error) {
	d.mu.Lock()
	if d.busy == nil {
		d.busy = map[string]bool{}
	}
	if d.busy[path] {
		d.mu.Unlock()
		return uuid, false, errReadNotDone
	}
	d.busy[path] = true
	d.mu.Unlock()
	type answer struct {
		uuid [16]byte
		ext  bool
		err  error
	}
	out := make(chan answer, 1)
	go func() {
		var a answer
		a.uuid, a.ext, a.err = d.read(path)
		d.mu.Lock()
		delete(d.busy, path)
		d.mu.Unlock()
		out <- a
	}()
	select {
	case a := <-out:
		return a.uuid, a.ext, a.err
	case <-time.After(d.wait):
		return uuid, false, errReadNotDone
	}
}

// readSuperblock reads the ext2/3/4 magic and UUID of a device.
func readSuperblock(path string) (uuid [16]byte, ext bool, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return uuid, false, err
	}
	defer f.Close()
	var b [128]byte
	if _, err = f.ReadAt(b[:], 1024); err != nil {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return uuid, false, err
	}
	copy(uuid[:], b[0x68:0x78])
	return uuid, binary.LittleEndian.Uint16(b[0x38:]) == 0xEF53, nil
}
