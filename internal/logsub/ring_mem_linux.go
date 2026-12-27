// SPDX-License-Identifier: Apache-2.0

//go:build linux

package logsub

import "syscall"

// ringBuffer returns n bytes of anonymous memory outside the Go heap: the
// pages are charged only when a line first lands on them, and the collector
// never sees or doubles them. release hands them back.
func ringBuffer(n int) (buf []byte, release func()) {
	b, err := syscall.Mmap(-1, 0, n, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return make([]byte, n), func() {}
	}
	return b, func() { _ = syscall.Munmap(b) }
}
