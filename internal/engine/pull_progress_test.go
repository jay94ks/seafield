// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"
	"time"

	"github.com/moby/moby/api/types/jsonstream"
)

// The total grows as the engine starts layers, a pull that says nothing new
// has not moved, and unpacking starts when everything is downloaded.
func TestPullProgressFollowsTheStream(t *testing.T) {
	var tracker pullTracker
	now := time.Unix(100, 0)
	say := func(id, status string, current, total int64) (PullProgress, bool) {
		now = now.Add(time.Second)
		m := jsonstream.Message{ID: id, Status: status}
		if total != 0 || current != 0 {
			m.Progress = &jsonstream.Progress{Current: current, Total: total}
		}
		return tracker.add(m, now)
	}
	if _, moved := say("latest", "Pulling from library/x", 0, 0); moved {
		t.Fatal("the tag line is no layer")
	}
	say("a", "Pulling fs layer", 0, 0)
	say("b", "Pulling fs layer", 0, 0)
	say("c", "Already exists", 0, 0)
	p, _ := say("a", "Downloading", 10, 100)
	if p.Bytes != 10 || p.Total != 100 || p.TotalKnown || p.Layers != 3 || p.Done != 1 || p.Unpacking {
		t.Fatalf("%+v", p)
	}
	if _, moved := say("a", "Downloading", 10, 100); moved {
		t.Fatal("nothing new moved the pull")
	}
	say("b", "Downloading", 50, 200)
	say("a", "Download complete", 0, 0)
	p, _ = say("a", "Extracting", 5, 100)
	if !p.TotalKnown || p.Total != 300 || p.Bytes != 150 || p.Unpacking {
		t.Fatalf("%+v", p)
	}
	say("b", "Download complete", 0, 0)
	p, _ = say("a", "Pull complete", 0, 0)
	if p.Bytes != 300 || p.Done != 2 || !p.Unpacking || !p.At.Equal(now) {
		t.Fatalf("%+v", p)
	}
	p, _ = say("b", "Pull complete", 0, 0)
	if p.Done != 3 || p.Unpacking {
		t.Fatalf("%+v", p)
	}
}

// A layer that finishes without ever naming a size does not keep the total
// open.
func TestPullProgressOfALayerWithoutSize(t *testing.T) {
	var tracker pullTracker
	p, _ := tracker.add(jsonstream.Message{ID: "a", Status: "Pulling fs layer"}, time.Unix(1, 0))
	if p.TotalKnown {
		t.Fatal("known before anything was said")
	}
	p, _ = tracker.add(jsonstream.Message{ID: "a", Status: "Download complete"}, time.Unix(2, 0))
	if !p.TotalKnown {
		t.Fatal("still open after the download")
	}
}
