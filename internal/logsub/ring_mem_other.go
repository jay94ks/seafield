// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package logsub

// ringBuffer returns n bytes of memory for the ring; this platform has no
// anonymous mapping here, so the Go heap holds them.
func ringBuffer(n int) (buf []byte, release func()) {
	return make([]byte, n), func() {}
}
