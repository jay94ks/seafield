// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func TestExitAskerAnswersAtALaterPass(t *testing.T) {
	woke := make(chan struct{}, 8)
	a := newExitAsker(1, func() { woke <- struct{}{} })
	ctx := context.Background()
	release := make(chan struct{})
	check := func(reason string, err error) *exitCheckRun {
		return &exitCheckRun{Timeout: time.Minute, Interval: 30 * time.Second, Run: func(context.Context) (contract.Result, exitSeen, error) {
			<-release
			return contract.Result{Reason: reason}, exitSeen{LastFailed: exitService{App: "data", Service: "postgres"}}, err
		}}
	}
	web := exitAsked{Key: "web", Generation: 1, Revision: 1}
	if _, done := a.ask(ctx, web, check("wait", nil)); done {
		t.Fatal("answered at once")
	}
	// One per container and the node's limit: nothing more starts.
	if _, done := a.ask(ctx, web, check("stop", nil)); done {
		t.Fatal("answered while running")
	}
	other := exitAsked{Key: "db", Generation: 1, Revision: 1}
	if _, done := a.ask(ctx, other, check("ready", nil)); done || a.byKey["db"] != nil {
		t.Fatal("over the limit")
	}
	release <- struct{}{}
	<-woke
	got, done := a.ask(ctx, web, check("stop", nil))
	if !done || got.Answer != exitWait || got.Interval != 30*time.Second || got.Seen.LastFailed.Service != "postgres" {
		t.Fatal(got, done)
	}
	// An answer for an older generation is thrown away and the new one asked.
	a.ask(ctx, web, check("stop", nil))
	release <- struct{}{}
	<-woke
	newer := exitAsked{Key: "web", Generation: 2, Revision: 2}
	if _, done := a.ask(ctx, newer, check("ready", nil)); done {
		t.Fatal("took the old generation's answer")
	}
	release <- struct{}{}
	<-woke
	if got, done := a.ask(ctx, newer, check("", nil)); !done || got.Answer != exitReady {
		t.Fatal(got, done)
	}
	for _, c := range []struct {
		reason string
		err    error
		why    string
	}{{"later", nil, exitUnknownReason}, {"ready", errors.New("x"), exitError}} {
		a.ask(ctx, web, check(c.reason, c.err))
		release <- struct{}{}
		<-woke
		if got, _ := a.ask(ctx, web, check("", nil)); got.Answer != exitNone || got.Reason != c.why {
			t.Fatal(got)
		}
	}
	slow := &exitCheckRun{Timeout: time.Millisecond, Run: func(ctx context.Context) (contract.Result, exitSeen, error) {
		<-ctx.Done()
		return contract.Result{}, exitSeen{}, ctx.Err()
	}}
	a.ask(ctx, web, slow)
	<-woke
	if got, _ := a.ask(ctx, web, slow); got.Reason != exitTimeout {
		t.Fatal(got)
	}
	if got, done := a.ask(ctx, web, nil); !done || got.Reason != exitNoPolicy {
		t.Fatal(got)
	}
}
