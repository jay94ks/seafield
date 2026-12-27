// SPDX-License-Identifier: Apache-2.0

package nodearchive

// Host is what the commands ask of the machine. The real one runs systemctl,
// dpkg and the engine; the tests use a fake that records the calls in order.
type Host interface {
	// Active reports whether a systemd unit is running.
	Active(unit string) (bool, error)
	// Installed lists the installed packages with their versions.
	// Installed lists the installed packages (not the removed ones with
	// leftover config) with their versions.
	Installed() ([]Package, error)
	// DebInfo reads the package name and version out of a deb file.
	DebInfo(path string) (Package, error)
	// Free is the free bytes of the filesystem holding dir.
	Free(dir string) (uint64, error)
	// Stop and Start act on a systemd unit; Reload is daemon-reload. Stopping
	// sfed leaves containers running (live-restore, KillMode=process).
	Stop(unit string) error
	Start(unit string) error
	Reload() error
	// Disable takes a unit out of the boot targets (systemctl disable).
	Disable(unit string) error
	// Install installs debs (downgrading when needed); Remove removes a package.
	Install(paths []string) error
	Remove(name string) error
	// RunningContainersBelow
	// lists the running containers that use a path at or below dir. An engine
	// that cannot be asked is an error, never an empty answer. A container
	// that only exists (stopped) is not listed: its paths come back with the
	// restore.
	// MountsBelow lists the mounts strictly below dir (dir itself is not one of them).
	MountsBelow(dir string) ([]string, error)
	// IsMountPoint says whether dir itself is a mount point (its own disk).
	IsMountPoint(dir string) (bool, error)
	// Unmount unmounts one mount point (not lazily: a busy mount is an error).
	Unmount(path string) error
	RunningContainersBelow(dir string) ([]UsedPath, error)
	// EngineState lists the engine's containers and networks.
	EngineState() (EngineState, error)
	// RunningClusterApps lists the running cluster-app containers (the web);
	// StopClusterApps stops them through the engine.
	RunningClusterApps() ([]string, error)
	StopClusterApps() error
	// SameFilesystem says whether a and b are on one filesystem, so a rename
	// between them is atomic.
	SameFilesystem(a, b string) (bool, error)
	// SocketReady waits for the daemon's control socket to open.
	SocketReady() error
}

// Engine is the container engine as the rollback needs it; sfed is up while
// it is used.
type Engine interface {
	State() (EngineState, error)
	// RemoveContainer removes a container by ID, forcibly.
	RemoveContainer(id string) error
	// RemoveNetwork removes a network by ID; one that still has a container
	// attached is an error.
	RemoveNetwork(id string) error
}
