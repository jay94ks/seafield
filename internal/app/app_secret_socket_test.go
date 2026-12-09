// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/peercred"
	"github.com/jay94ks/seafield/internal/sfev"
)

func TestSecretSocketRevisionNamesTheReadSetOnly(t *testing.T) {
	a, b := socketRevision([32]byte{1}), socketRevision([32]byte{2})
	if a == b || a != socketRevision([32]byte{1}) || len(a) != 32 {
		t.Fatal(a, b)
	}
}

// An endpoint whose task this server no longer runs is closed and its
// socket removed; one whose task still runs stays.
func TestRetainSecretSocketsClosesTasksNoLongerHere(t *testing.T) {
	r := &Runtime{}
	open := func(key string) string {
		dir := t.TempDir()
		anchor, err := peercred.Open(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		e, err := sfev.Open(sfev.Config{Name: key, Dir: dir, Anchor: anchor, UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Fetch: func(context.Context) (sfev.Snapshot, error) { return sfev.Snapshot{}, sfev.ErrDenied }, Logf: t.Logf})
		if err != nil {
			t.Fatal(err)
		}
		if r.secretSockets.open == nil {
			r.secretSockets.open = map[string]*secretSocket{}
		}
		r.secretSockets.open[key] = &secretSocket{endpoint: e, anchor: anchor}
		return filepath.Join(dir, sfev.SocketName)
	}
	kept, gone := open("workload/task/kept"), open("workload/task/gone")
	r.retainSecretSockets(map[string]bool{"workload/task/kept": true})
	if _, err := os.Lstat(kept); err != nil {
		t.Fatal("running task's socket closed", err)
	}
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Fatal("socket of a task no longer here left open")
	}
	if len(r.secretSockets.open) != 1 {
		t.Fatal(len(r.secretSockets.open))
	}
	r.closeSecretSockets()
	if _, err := os.Lstat(kept); !os.IsNotExist(err) || len(r.secretSockets.open) != 0 {
		t.Fatal("closeSecretSockets left a socket")
	}
}

// A socket task's logs stay masked while a renewal is pending: the values
// the app was last given are masked; with none, the logs are refused.
func TestSocketLogValuesKeepWhatTheAppHolds(t *testing.T) {
	if _, err := socketLogValues(nil, nil, errSocketPending); !errors.Is(err, errSocketPending) {
		t.Fatal("pending with nothing served did not refuse", err)
	}
	if _, err := socketLogValues(map[string]string{"K": "old"}, nil, sfev.ErrDenied); !errors.Is(err, sfev.ErrDenied) {
		t.Fatal("a denied approval kept masking with old values", err)
	}
	got, err := socketLogValues(map[string]string{"K": "old"}, nil, errSocketPending)
	if err != nil || len(got) != 1 || string(got["K"]) != "old" {
		t.Fatal("pending renewal lost the served values", got, err)
	}
	got, err = socketLogValues(map[string]string{"K": "old", "S": "same"}, map[string]string{"K": "new", "S": "same", "N": "added"}, nil)
	if err != nil || string(got["K"]) != "old" || string(got["K #2"]) != "new" || string(got["S"]) != "same" || string(got["N"]) != "added" || len(got) != 4 {
		t.Fatal("current and served values not both masked", got, err)
	}
}

// A container's socket history keeps every value it was given, across
// renewals and a reopened endpoint, and starts over for a new container.
func TestSocketHistoryKeepsEveryValueOfTheContainer(t *testing.T) {
	r := &Runtime{}
	r.recordServed("task", "c1", time.Time{}, 1, map[string]string{"K": "v1"})
	r.recordServed("task", "c1", time.Time{}, 2, map[string]string{"K": "v2"})
	r.recordServed("task", "c1", time.Time{}, 2, map[string]string{"K": "v2"})
	h := r.secretSockets.served["task"]
	if h.first != 1 || len(h.values) != 2 || h.values["K"] != "v1" || h.values["K #2"] != "v2" {
		t.Fatal("history lost a value", h)
	}
	r.recordServed("task", "c2", time.Time{}, 1, map[string]string{"K": "v3"})
	if h := r.secretSockets.served["task"]; len(h.values) != 1 || h.values["K"] != "v3" {
		t.Fatal("a new container inherited the old one's values", h)
	}
	r.recordServed("late", "c1", sfcdStarted.Add(-time.Minute), 3, map[string]string{"K": "v"})
	if _, err := r.secretSocketLogValues(context.Background(), "late"); !errors.Is(err, errSocketHistory) {
		t.Fatal("history begun after a renewal still masked the logs", err)
	}
	r.retainSecretSockets(map[string]bool{"task": true})
	if _, ok := r.secretSockets.served["late"]; ok {
		t.Fatal("history of a task gone from this server kept")
	}
}

// A container created after this sfcd started was only ever served by it,
// so its history is complete even when the first value it got was a
// renewal's (its first fetch failed); an older one needs generation 1.
func TestSocketHistoryCompleteForContainersThisSfcdCreated(t *testing.T) {
	before, after := sfcdStarted.Add(-time.Minute), sfcdStarted.Add(time.Second)
	for _, c := range []struct {
		created time.Time
		first   uint64
		want    bool
	}{
		{after, 2, true},
		{after, 0, true},
		{before, 1, true},
		{before, 2, false},
		{time.Time{}, 3, false},
		{time.Time{}, 0, false},
	} {
		if got := socketHistoryComplete(c.created, c.first); got != c.want {
			t.Errorf("created %v first %d: complete %v, want %v", c.created, c.first, got, c.want)
		}
	}
}
