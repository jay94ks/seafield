// SPDX-License-Identifier: Apache-2.0

// Package fdstore keeps file descriptors in the service manager's FD store
// (systemd sd_notify FDSTORE=1) so a restarted sfcd gets them back as
// LISTEN_FDS. The unit needs FileDescriptorStoreMax= and NotifyAccess=main.
// Without NOTIFY_SOCKET every call is a no-op and nothing is inherited.
// Users: shared Volume mounts of other servers (volumeshare/remote) and
// the ingress gateway's listening sockets (listen.go).
package fdstore

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// ErrFDStoreUnavailable: sfcd does not run under a service manager with a socket.
var ErrFDStoreUnavailable = errors.New("fdstore: no NOTIFY_SOCKET")

// FDStoreAvailable reports whether stored descriptors can come back.
func FDStoreAvailable() bool { return os.Getenv("NOTIFY_SOCKET") != "" }

func validFDName(name string) bool {
	if name == "" || len(name) > 255 {
		return false
	}
	for _, r := range name {
		if r < 0x21 || r > 0x7e || r == ':' {
			return false
		}
	}
	return true
}

func fdNotify(state string, fds []int) error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return ErrFDStoreUnavailable
	}
	if path[0] == '@' {
		path = "\x00" + path[1:]
	}
	sock, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(sock)
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	return unix.Sendmsg(sock, []byte(state), oob, &unix.SockaddrUnix{Name: path}, 0)
}

// StoreFD hands fd to the store under name. The store keeps its own copy;
// the caller still owns fd.
func StoreFD(name string, fd int) error {
	if !validFDName(name) {
		return errors.New("fdstore: bad name")
	}
	return fdNotify("FDSTORE=1\nFDNAME="+name+"\n", []int{fd})
}

// RemoveFD drops every stored descriptor named name.
func RemoveFD(name string) error {
	if !validFDName(name) {
		return errors.New("fdstore: bad name")
	}
	return fdNotify("FDSTOREREMOVE=1\nFDNAME="+name+"\n", nil)
}

var (
	fdOnce       sync.Once
	inheritedFDs map[string][]*os.File
)

// InheritedFDs returns the descriptors this process got back, by name (one
// name may come several times). It reads LISTEN_* once and clears them so
// children do not see them. Callers take what they use with TakeFD.
func InheritedFDs() map[string][]*os.File {
	fdOnce.Do(func() {
		inheritedFDs = map[string][]*os.File{}
		defer func() {
			for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
				_ = os.Unsetenv(k)
			}
		}()
		if pid, err := strconv.Atoi(os.Getenv("LISTEN_PID")); err != nil || pid != os.Getpid() {
			return
		}
		n, err := strconv.Atoi(os.Getenv("LISTEN_FDS"))
		if err != nil || n <= 0 {
			return
		}
		names := strings.Split(os.Getenv("LISTEN_FDNAMES"), ":")
		for i := 0; i < n; i++ {
			fd := 3 + i
			unix.CloseOnExec(fd)
			name := "unknown"
			if i < len(names) && names[i] != "" {
				name = names[i]
			}
			inheritedFDs[name] = append(inheritedFDs[name], os.NewFile(uintptr(fd), name))
		}
	})
	return inheritedFDs
}

var fdTakeMu sync.Mutex

// TakeFD removes and returns the inherited descriptors named name.
func TakeFD(name string) []*os.File {
	all := InheritedFDs()
	fdTakeMu.Lock()
	defer fdTakeMu.Unlock()
	fs := all[name]
	delete(all, name)
	return fs
}

// FDNames lists inherited names not taken yet.
func FDNames() []string {
	all := InheritedFDs()
	fdTakeMu.Lock()
	defer fdTakeMu.Unlock()
	out := make([]string, 0, len(all))
	for name := range all {
		out = append(out, name)
	}
	return out
}

// SetInheritedFDs replaces what InheritedFDs returns, for tests that play the
// service manager inside one process.
func SetInheritedFDs(m map[string][]*os.File) {
	fdOnce.Do(func() {})
	fdTakeMu.Lock()
	defer fdTakeMu.Unlock()
	inheritedFDs = m
}
