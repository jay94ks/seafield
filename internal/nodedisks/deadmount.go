// SPDX-License-Identifier: Apache-2.0

package nodedisks

import (
	"bufio"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/observability"
)

// DeadMount reports whether path is an ext4 mount whose device is no longer
// in inventory: a disk pulled while mounted. Reading such a mount only gives
// I/O errors, and only a lazy unmount lets go of it.
func DeadMount(path string, inventory observability.Devices) bool {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer f.Close()
	return deadMount(io.LimitReader(f, 16<<20), path, inventory)
}

func deadMount(r io.Reader, path string, inventory observability.Devices) bool {
	if path == "" || path == "/" {
		return false
	}
	for _, d := range inventory.Disks {
		for _, p := range d.Parts {
			if slices.Contains(p.Mounted(), path) {
				return false // a present device is mounted there
			}
		}
	}
	decode := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		left, right, ok := strings.Cut(s.Text(), " - ")
		if !ok {
			continue
		}
		l, rt := strings.Fields(left), strings.Fields(right)
		if len(l) >= 5 && len(rt) >= 1 && decode.Replace(l[4]) == path && rt[0] == "ext4" {
			return true
		}
	}
	return false
}
