// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestTransientOnlyCoversElectionAndLostReplies(t *testing.T) {
	for code, want := range map[string]bool{"not-leader": true, "unavailable": true, "unknown": true, "denied": false, "invalid": false, "transport": false} {
		if got := transient(&userauth.Error{Code: code}); got != want {
			t.Fatalf("%s: transient=%v want %v", code, got, want)
		}
	}
	if transient(errors.New("not-leader")) || transient(nil) {
		t.Fatal("an untyped or nil error is not a transient refusal")
	}
}

func shortTransientPause(t *testing.T) {
	old := transientPause
	transientPause = time.Millisecond
	t.Cleanup(func() { transientPause = old })
}

func TestSettleSendAsksAgainAcrossALeaderChange(t *testing.T) {
	shortTransientPause(t)
	firsts, agains := 0, 0
	reply, err := settleSend(context.Background(),
		func() (userauth.Reply, error) { firsts++; return userauth.Reply{}, &userauth.Error{Code: "not-leader"} },
		func() (userauth.Reply, error) {
			agains++
			if agains < 3 {
				return userauth.Reply{}, &userauth.Error{Code: "unavailable"}
			}
			return userauth.Reply{Code: "ok"}, nil
		})
	if err != nil || reply.Code != "ok" || firsts != 1 || agains != 3 {
		t.Fatalf("reply=%+v err=%v first=%d again=%d", reply, err, firsts, agains)
	}
}

func TestSettleSendStopsOnFinalRefusalOrDeadline(t *testing.T) {
	shortTransientPause(t)
	agains := 0
	_, err := settleSend(context.Background(),
		func() (userauth.Reply, error) { return userauth.Reply{}, &userauth.Error{Code: "denied"} },
		func() (userauth.Reply, error) { agains++; return userauth.Reply{}, nil })
	var denied *userauth.Error
	if agains != 0 || !errors.As(err, &denied) || denied.Code != "denied" {
		t.Fatalf("a final refusal was retried: again=%d err=%v", agains, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = settleSend(ctx,
		func() (userauth.Reply, error) { return userauth.Reply{}, &userauth.Error{Code: "not-leader"} },
		func() (userauth.Reply, error) { agains++; return userauth.Reply{}, nil })
	if agains != 0 || !transient(err) {
		t.Fatalf("an ended context kept retrying: again=%d err=%v", agains, err)
	}
}

func TestFollowKeepsWaitingAcrossALeaderChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	shortTransientPause(t)
	var stderr bytes.Buffer
	c := &cli.Context{Ctx: context.Background(), Out: &bytes.Buffer{}, Err: &stderr}
	calls := 0
	st, line, err := (&globals{}).follow(c, &session{}, "abcd", func(*cli.Context) (cli.State, string, error) {
		calls++
		if calls < 3 {
			return "", "", &userauth.Error{Code: "not-leader"}
		}
		return cli.Done, "deleted", nil
	})
	if err != nil || st != cli.Done || line != "deleted" || calls != 3 {
		t.Fatalf("st=%s line=%q err=%v calls=%d", st, line, err, calls)
	}
	if _, _, err = (&globals{}).follow(c, &session{}, "abcd", func(*cli.Context) (cli.State, string, error) {
		return "", "", &userauth.Error{Code: "denied"}
	}); err == nil || transient(err) {
		t.Fatalf("a final refusal must end waiting: %v", err)
	}
}

// A first send refused for authentication, permission or input was never
// submitted, so send reports it as not applied, not as an unknown outcome.
func TestRefusedOnlyCoversRefusalsBeforeSubmit(t *testing.T) {
	for code, want := range map[string]bool{"denied": true, "invalid": true, "unknown": false, "unavailable": false, "not-leader": false, "expired": false, "conflict": false} {
		if got := refused(&userauth.Error{Code: code}); got != want {
			t.Fatalf("%s: refused=%v want %v", code, got, want)
		}
	}
	if refused(errors.New("denied")) || refused(nil) {
		t.Fatal("an untyped or nil error is not a refusal")
	}
}

// A book the server cannot read answers "unavailable" for ever; a waiting
// path stops after transientLimit instead of hanging (#1398).
func TestTransientRetriesStopAfterTheLimit(t *testing.T) {
	shortTransientPause(t)
	old := transientLimit
	transientLimit = 20 * time.Millisecond
	t.Cleanup(func() { transientLimit = old })
	done := make(chan error, 1)
	go func() {
		_, err := settleSend(context.Background(),
			func() (userauth.Reply, error) { return userauth.Reply{}, &userauth.Error{Code: "unavailable"} },
			func() (userauth.Reply, error) { return userauth.Reply{}, &userauth.Error{Code: "unavailable"} })
		done <- err
	}()
	select {
	case err := <-done:
		var e *userauth.Error
		if !errors.As(err, &e) || e.Code != "unavailable" {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("settleSend kept retrying an unavailable answer past transientLimit")
	}
	var run transientRun
	unavailable := &userauth.Error{Code: "unavailable"}
	if !run.again(unavailable) {
		t.Fatal("first transient answer must be retried")
	}
	time.Sleep(30 * time.Millisecond)
	if run.again(unavailable) {
		t.Fatal("a run longer than the limit must stop")
	}
	if run.again(nil) || !run.again(unavailable) {
		t.Fatal("an answer that is not transient must start a new run")
	}
}
