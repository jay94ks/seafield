// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"net"
	"runtime"

	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// announce sends the unsolicited ARP the engine sends when it brings a
// container's interface up, so that neighbours of an address used before drop
// the earlier container's MAC. key is the container's network namespace.
func announce(key, iface string, ip net.IP) error {
	ip = ip.To4()
	if ip == nil {
		return nil
	}
	target, err := netns.GetFromPath(key)
	if err != nil {
		return err
	}
	defer target.Close()
	done := make(chan error, 1)
	go func() {
		// The thread ends with this goroutine if it cannot go back.
		runtime.LockOSThread()
		own, err := netns.Get()
		if err != nil {
			done <- err
			return
		}
		defer own.Close()
		if err = netns.Set(target); err != nil {
			done <- err
			return
		}
		err = sendARP(iface, ip)
		if back := netns.Set(own); back == nil {
			runtime.UnlockOSThread()
		}
		done <- err
	}()
	return <-done
}

func sendARP(iface string, ip net.IP) error {
	link, err := net.InterfaceByName(iface)
	if err != nil {
		return err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	broadcast := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	frame := append(append(append([]byte{}, broadcast...), link.HardwareAddr...),
		0x08, 0x06, 0, 1, 0x08, 0, 6, 4, 0, 1)
	frame = append(append(frame, link.HardwareAddr...), ip...)
	frame = append(append(frame, make([]byte, 6)...), ip...)
	to := &unix.SockaddrLinklayer{Ifindex: link.Index, Halen: 6}
	copy(to.Addr[:], broadcast)
	return unix.Sendto(fd, frame, 0, to)
}
