// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package fdstore

import (
	"errors"
	"os"
)

// Seafield runs on Linux only; elsewhere nothing is stored or inherited.

var ErrFDStoreUnavailable = errors.New("fdstore: no NOTIFY_SOCKET")

func FDStoreAvailable() bool                { return false }
func StoreFD(string, int) error             { return ErrFDStoreUnavailable }
func RemoveFD(string) error                 { return ErrFDStoreUnavailable }
func InheritedFDs() map[string][]*os.File   { return map[string][]*os.File{} }
func TakeFD(string) []*os.File              { return nil }
func FDNames() []string                     { return nil }
func SetInheritedFDs(map[string][]*os.File) {}
