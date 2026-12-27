// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/observability"
)

// A report shows new numbers at most every ten seconds, carries none when
// progress is not sent, and numbers alone are no new answer.
func TestImageProgressInReports(t *testing.T) {
	answer := observability.ImageFetch{Tenant: "t", App: "a", Operation: "o", Wave: 1, Images: "0123456789abcdef", State: observability.FetchPulling}
	job := &imageWave{answer: answer}
	w := &imageWaves{jobs: map[string]*imageWave{"k": job}}
	job.progress.set(engine.PullProgress{Bytes: 1, Total: 10, Layers: 1, At: time.Unix(5, 0)})

	raw, err := json.Marshal(w.reports(false)[0])
	if err != nil || strings.Contains(string(raw), "Progress") {
		t.Fatal("numbers a member without the feature cannot read:", string(raw), err)
	}
	first := w.reports(true)[0]
	if first.Progress.Bytes != 1 || first.Progress.At != 5000 {
		t.Fatalf("%+v", first.Progress)
	}
	job.progress.set(engine.PullProgress{Bytes: 2, Total: 10, Layers: 1, At: time.Unix(6, 0)})
	if got := w.reports(true)[0]; got.Progress.Bytes != 1 {
		t.Fatal("a new number at once:", got.Progress.Bytes)
	}
	job.progress.at = time.Now().Add(-pullProgressEvery)
	next := w.reports(true)[0]
	if next.Progress.Bytes != 2 {
		t.Fatal(next.Progress.Bytes)
	}
	a, b := answersOnly([]observability.ImageFetch{first}), answersOnly([]observability.ImageFetch{next})
	if a[0] != b[0] || first.Progress.Bytes != 1 {
		t.Fatal("numbers alone are a new answer")
	}
}
