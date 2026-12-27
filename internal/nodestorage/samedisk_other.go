//go:build !linux

// SPDX-License-Identifier: Apache-2.0

package nodestorage

// SameDisk: node storage runs on Linux only.
func SameDisk(current, original Directory) error {
	if current.MatchesOriginal(original) {
		return nil
	}
	return ErrStorage
}
