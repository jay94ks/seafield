// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestFollowPauseEndsWithTheRebootLine(t *testing.T) {
	var out strings.Builder
	calls := 0
	followPause(context.Background(), &out, "node-c", 1, time.Minute, time.Minute, time.Millisecond, func(context.Context) (control.PauseStatus, error) {
		calls++
		if calls == 1 {
			// The record of an earlier pause is not this one's.
			return control.PauseStatus{Revision: 1, Done: true}, nil
		}
		return control.PauseStatus{Revision: 2, Done: true, Total: 2, Stopped: 1, Left: []control.PauseLeft{{Name: "db", Why: "no answer"}}}, nil
	})
	want := "node-c: 1 of 2 containers stopped\n  still running: db (no answer)\nnode-c may be rebooted\n"
	if calls != 2 || out.String() != want {
		t.Fatal(calls, out.String())
	}
	out.Reset()
	followPause(context.Background(), &out, "node-c", 1, 20*time.Millisecond, time.Minute, time.Millisecond, func(context.Context) (control.PauseStatus, error) {
		return control.PauseStatus{Revision: 2, Total: 1, Left: []control.PauseLeft{{Name: "web"}}}, nil
	})
	if !strings.HasSuffix(out.String(), "still running: web (not stopped yet)\nnode-c may be rebooted\n") {
		t.Fatal(out.String())
	}
}

func TestFollowPauseEndsWhenItCanLearnNoMore(t *testing.T) {
	for _, c := range []struct {
		name, want string
		read       func(int) (control.PauseStatus, error)
	}{
		{"no such read", "n: this cluster cannot say how far it is; the pause goes on\nn may be rebooted\n",
			func(int) (control.PauseStatus, error) { return control.PauseStatus{}, errPauseUnreadable }},
		{"silent", "n may be rebooted\n",
			func(int) (control.PauseStatus, error) { return control.PauseStatus{}, errors.New("gone") }},
		{"resumed", "n: the pause is over\n",
			func(int) (control.PauseStatus, error) { return control.PauseStatus{Mark: 3}, nil }},
		{"lifted", "n: 0 of 1 containers stopped\nn: the pause is over\n",
			func(i int) (control.PauseStatus, error) {
				if i == 0 {
					return control.PauseStatus{Mark: 2, Paused: true, Revision: 2, Total: 1}, nil
				}
				return control.PauseStatus{Mark: 2, Paused: true}, nil
			}},
	} {
		var out strings.Builder
		i := -1
		began := time.Now()
		followPause(context.Background(), &out, "n", 1, time.Minute, 30*time.Millisecond, time.Millisecond, func(context.Context) (control.PauseStatus, error) {
			i++
			return c.read(i)
		})
		if !strings.HasSuffix(out.String(), c.want) || time.Since(began) > 10*time.Second {
			t.Fatal(c.name, out.String())
		}
	}
}
