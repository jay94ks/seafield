// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A node job book full of finished jobs must still take the next job
// (근본 수정 6): the oldest finished record goes. A book full of jobs still
// running refuses with a reason and stays as it was.
func TestNodeJobsBeginMakesRoomFromFinishedJobs(t *testing.T) {
	var book ImageCacheJobs
	for i := 0; i < maxNodeJobs; i++ {
		st := "done"
		if i == 0 {
			st = "running"
		}
		book.Records = append(book.Records, ImageCacheRecord{Operation: fmt.Sprintf("op-%d", i), State: st})
	}
	before := book.Records
	if code, why := book.Begin(ImageCacheRecord{Operation: "next", State: "queued"}, nil, nil); code != state.Applied {
		t.Fatalf("Begin on a book full of finished jobs = %v %q, want applied", code, why)
	}
	if len(book.Records) != maxNodeJobs {
		t.Fatalf("records = %d, want %d", len(book.Records), maxNodeJobs)
	}
	if _, ok := book.Record("op-1"); ok {
		t.Fatal("the oldest finished record op-1 was kept")
	}
	if _, ok := book.Record("op-0"); !ok {
		t.Fatal("the running record op-0 was dropped")
	}
	if before[1].Operation != "op-1" {
		t.Fatal("Begin changed the old records array")
	}

	for i := range book.Records {
		book.Records[i].State = "running"
	}
	keep := len(book.Records)
	code, why := book.Begin(ImageCacheRecord{Operation: "more", State: "queued"}, nil, nil)
	if code != state.NotMet || why == "" {
		t.Fatalf("Begin on a book full of running jobs = %v %q, want not-met with a reason", code, why)
	}
	if len(book.Records) != keep {
		t.Fatal("a refused Begin changed the book")
	}
}

// The operation id check sees the records before any go: the oldest
// finished job's id is refused in the command that would let it go.
func TestNodeJobsBeginChecksOperationBeforeMakingRoom(t *testing.T) {
	var book ImageCacheJobs
	for i := 0; i < maxNodeJobs; i++ {
		book.Records = append(book.Records, ImageCacheRecord{Operation: fmt.Sprintf("op-%d", i), State: "done"})
	}
	if code, _ := book.Begin(ImageCacheRecord{Operation: "op-0", State: "queued"}, nil, nil); code != state.NotMet {
		t.Fatalf("Begin with the oldest finished job's operation = %v, want not-met", code)
	}
}
