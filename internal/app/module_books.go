// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// testModuleStep is for tests only (devel/design/module-event-loop.md E3):
// when set, every module step runs inside it, so a test can attribute the
// committed-state reads of the step to the step and check them against the
// books the step declares. Production never sets it. Tests that set it do
// not run in parallel.
var testModuleStep atomic.Pointer[func(step string, run func())]

func runModuleStep(step string, run func()) {
	if f := testModuleStep.Load(); f != nil {
		(*f)(step, run)
		return
	}
	run()
}

// imageBuildBooks are what the image build cleanup steps read.
var imageBuildBooks = []string{control.ImageBuildKey, control.CatalogKey, control.MembersKey}

// bookWakeKeys turns books into Books wake keys: the book key itself and
// the prefix of the records stored under it (one record per key).
func bookWakeKeys(books []string) []string {
	out := make([]string, 0, 2*len(books))
	for _, b := range books {
		out = append(out, b, b+"/")
	}
	return out
}

// bookCovers reports whether a key (or a prefix read, ending in "*") read
// by a step lies inside one of its books.
func bookCovers(books []string, read string) bool {
	prefix := strings.HasSuffix(read, "*")
	key := strings.TrimSuffix(read, "*")
	for _, b := range books {
		if key == b || strings.HasPrefix(key, b+"/") {
			return true
		}
		// A prefix read of the book's own records ("control/x/") is the book.
		if prefix && key == b+"/" {
			return true
		}
	}
	return false
}
