// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package lifecycle

func physicalMemory() int64 { return 0 }
