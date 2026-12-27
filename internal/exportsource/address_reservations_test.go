// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An export carries definitions, never address reservations: the book also
// holds the address of a generation a takeover left behind, which must not
// come up as a live address on the importing cluster.
func TestExportReadsNoAddressReservations(t *testing.T) {
	for _, dir := range []string{".", "../exportsnapshot", "../exportbundle"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal("no sources", dir, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, read := range []string{"AddressBook", ".Allocations", "AllocationOf"} {
				if strings.Contains(string(raw), read) {
					t.Errorf("%s reads address reservations (%s): leave out what Journal.Left names", file, read)
				}
			}
		}
	}
}
