// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/engine"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/moby/moby/api/types/mount"
)

// Volumes of Seafield's built-in "sfc" driver (purpose 35, seafield/docs/
// sfcd-socket.md): sfed keeps no data for them and asks sfcd at each driver
// call. create when a container or the API names one, mount with the
// container's ID at start (sfcd answers with a directory descriptor, never
// a path), unmount after it stops, remove when the API removes one. A
// refusal fails the action as in sfed. sfed clones the descriptor's mount
// tree onto its own path; the fake only checks the descriptor against the
// answer and reports the directory it names as the volume's mountpoint.

const sfcVolumeDriver = "sfc"

type volCreateQ struct {
	engine.Request
	Name string
	Opts map[string]string
}

type volMountQ struct {
	engine.Request
	Name, MountID, ContainerID string
}

type volUnmountQ struct {
	engine.Request
	Name, MountID string
}

type volRemoveQ struct {
	engine.Request
	Name string
}

// sfcMount reports whether m is a volume of the sfc driver: named so by its
// driver config, or an existing sfc volume. The caller holds e.mu.
func (e *Engine) sfcMount(m mount.Mount) bool {
	if m.Type != mount.TypeVolume || m.Source == "" {
		return false
	}
	if m.VolumeOptions != nil && m.VolumeOptions.DriverConfig != nil && m.VolumeOptions.DriverConfig.Name != "" {
		return m.VolumeOptions.DriverConfig.Name == sfcVolumeDriver
	}
	v := e.volumes[m.Source]
	return v != nil && v.Driver == sfcVolumeDriver
}

// createSFCVolume asks sfcd create for name and keeps the volume it
// accepts; sfcd accepts only volumes it made itself. The caller holds e.mu.
func (e *Engine) createSFCVolume(name string, labels, opts map[string]string) (*vol, error) {
	if v := e.volumes[name]; v != nil {
		if v.Driver != sfcVolumeDriver {
			return nil, fmt.Errorf("create %s: volume name is already in use with driver %q", name, v.Driver)
		}
		return v, nil
	}
	if opts == nil {
		opts = map[string]string{}
	}
	a, err := e.askLocked(sfcp.EngineVolume, volCreateQ{Request: e.envelopeLocked("create"), Name: name, Opts: opts})
	if err == nil {
		closeFDs(a.FDs)
		var r struct {
			engine.Reply
			Name string
		}
		if err = a.decode(&r); err == nil && r.Name != name {
			err = fmt.Errorf("sfcd answered for volume %q", r.Name)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	if v := e.volumes[name]; v != nil {
		return v, nil
	}
	if labels == nil {
		labels = map[string]string{}
	}
	v := &vol{Name: name, Driver: sfcVolumeDriver, Created: time.Now().UTC(), Labels: labels, Options: opts}
	e.volumes[name] = v
	e.emit("volume", "create", name, map[string]string{"driver": sfcVolumeDriver})
	return v, nil
}

// removeSFCVolume removes v once sfcd agrees. The caller holds e.mu.
func (e *Engine) removeSFCVolume(v *vol) error {
	a, err := e.askLocked(sfcp.EngineVolume, volRemoveQ{Request: e.envelopeLocked("remove"), Name: v.Name})
	if err == nil {
		closeFDs(a.FDs)
		err = a.decode(nil)
	}
	if err != nil {
		return fmt.Errorf("remove %s: %w", v.Name, err)
	}
	if e.volumes[v.Name] == v {
		delete(e.volumes, v.Name)
		e.emit("volume", "destroy", v.Name, map[string]string{"driver": sfcVolumeDriver})
	}
	return nil
}

// mountSFCVolumes asks mount for each sfc volume of c, in mount order, with
// the mount ID sfed gave it at create. One refused fails the start and
// unmounts those already mounted. The caller holds e.mu.
func (e *Engine) mountSFCVolumes(c *ctr) error {
	var done []mount.Mount
	for _, m := range c.HostConfig.Mounts {
		if !e.sfcMount(m) {
			continue
		}
		if err := e.mountSFCVolume(c, m); err != nil {
			for _, d := range done {
				e.unmountSFCVolume(c, d)
			}
			return fmt.Errorf("error while mounting volume '%s': %w", m.Source, err)
		}
		done = append(done, m)
	}
	return nil
}

func (e *Engine) mountSFCVolume(c *ctr, m mount.Mount) error {
	id := c.mountIDs[m.Target]
	a, err := e.askLocked(sfcp.EngineVolume, volMountQ{Request: e.envelopeLocked("mount"), Name: m.Source, MountID: id, ContainerID: c.ID})
	if err != nil {
		return err
	}
	defer closeFDs(a.FDs)
	var r struct {
		engine.Reply
		ReadOnly bool
		Dev, Ino uint64
	}
	if err = a.decode(&r); err != nil {
		return err
	}
	if len(a.FDs) != 1 {
		return fmt.Errorf("sfcd passed %d descriptors for the mount", len(a.FDs))
	}
	var st syscall.Stat_t
	if err = syscall.Fstat(a.FDs[0], &st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return errors.New("sfcd passed a descriptor that is not a directory")
	}
	if (r.Dev != 0 || r.Ino != 0) && (uint64(st.Dev) != r.Dev || st.Ino != r.Ino) {
		return fmt.Errorf("sfcd descriptor is %d:%d, answer says %d:%d", st.Dev, st.Ino, r.Dev, r.Ino)
	}
	dir, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(a.FDs[0]))
	if err != nil {
		return err
	}
	if v := e.volumes[m.Source]; v != nil {
		v.Mountpoint = dir
	}
	return nil
}

// unmountSFCVolumes tells sfcd c's sfc volumes are detached. The caller
// holds e.mu.
func (e *Engine) unmountSFCVolumes(c *ctr) {
	for _, m := range c.HostConfig.Mounts {
		if e.sfcMount(m) {
			e.unmountSFCVolume(c, m)
		}
	}
}

func (e *Engine) unmountSFCVolume(c *ctr, m mount.Mount) {
	a, err := e.askLocked(sfcp.EngineVolume, volUnmountQ{Request: e.envelopeLocked("unmount"), Name: m.Source, MountID: c.mountIDs[m.Target]})
	if err == nil {
		closeFDs(a.FDs)
	}
}
