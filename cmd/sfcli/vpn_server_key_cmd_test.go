// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

// fakeKeyNode is a fake node: start answers, then each status answers the next state.
type fakeKeyNode struct {
	startErr    error
	start       api.VPNKeyReply
	states      []api.VPNKeyReply // status answers in order; the last one repeats
	statusErr   error
	cancelReply api.VPNKeyReply
	calls       []string
	started     api.VPNKeyQuery
}

func (f *fakeKeyNode) ask(_ context.Context, q api.VPNKeyQuery) (api.VPNKeyReply, error) {
	f.calls = append(f.calls, q.Op)
	switch q.Op {
	case api.VPNKeyStart:
		f.started = q
		return f.start, f.startErr
	case api.VPNKeyStatus:
		if f.statusErr != nil {
			return api.VPNKeyReply{}, f.statusErr
		}
		r := f.states[0]
		if len(f.states) > 1 {
			f.states = f.states[1:]
		}
		return r, nil
	}
	return f.cancelReply, nil
}

func runChange(f *fakeKeyNode, command string, confirm func() error) (string, error) {
	var out bytes.Buffer
	err := changeServerKey(context.Background(), &out, f.ask, "jay1", command, 80*time.Millisecond, 5*time.Millisecond, confirm)
	return out.String(), err
}

func yes() error { return nil }

func TestRecreateSaysDoneOnlyWhenSfvdReports(t *testing.T) {
	f := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open", Before: "aaaa"},
		states: []api.VPNKeyReply{{State: "open"}, {State: "open"}, {State: "done", KeyID: "bbbb"}}}
	out, err := runChange(f, api.VPNKeyRecreate, yes)
	if err != nil || !strings.Contains(out, "done: jay1 serves with server key bbbb (was aaaa)") || !strings.Contains(out, "download their settings again") || f.started.Command != api.VPNKeyRecreate {
		t.Fatalf("out=%q err=%v started=%+v", out, err, f.started)
	}
	if strings.Contains(out, "not done") {
		t.Fatalf("out=%q", out)
	}
}

func TestDestroySaysWhatItCostsAndWhatIsTrueAfter(t *testing.T) {
	f := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open", Before: "aaaa"}, states: []api.VPNKeyReply{{State: "done"}}}
	out, err := runChange(f, api.VPNKeyDestroy, yes)
	if err != nil || !strings.Contains(out, "serves no VPN until a key is made again") || !strings.Contains(out, "done: jay1 holds no server key now (was aaaa)") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestADeclinedConfirmationAsksNothing(t *testing.T) {
	f := &fakeKeyNode{}
	if _, err := runChange(f, api.VPNKeyRecreate, func() error { return errors.New("declined") }); err == nil || len(f.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, f.calls)
	}
}

func TestFailuresSayWhatIsTrue(t *testing.T) {
	// refused: another command is open, or sfvd is not there.
	f := &fakeKeyNode{start: api.VPNKeyReply{State: "refused", Reason: "a command for this node's server key is already in progress"}}
	if _, err := runChange(f, api.VPNKeyRecreate, yes); err == nil || !strings.HasPrefix(err.Error(), "not done: a command") {
		t.Fatalf("refused: %v", err)
	}
	// the node cannot be asked.
	g := &fakeKeyNode{startErr: errors.New("no route")}
	if _, err := runChange(g, api.VPNKeyRecreate, yes); err == nil || !strings.Contains(err.Error(), "could not be asked") {
		t.Fatalf("unreachable: %v", err)
	}
	// sfvd failed with a reason: the key is as it was.
	h := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open"}, states: []api.VPNKeyReply{{State: "failed", Reason: "the state directory is read-only"}}}
	if _, err := runChange(h, api.VPNKeyRecreate, yes); err == nil || !strings.Contains(err.Error(), "read-only") || !strings.Contains(err.Error(), "as it was") {
		t.Fatalf("failed: %v", err)
	}
	// the node forgot the command.
	k := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open"}, states: []api.VPNKeyReply{{State: "unknown"}}}
	if _, err := runChange(k, api.VPNKeyRecreate, yes); err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("unknown: %v", err)
	}
	// sfvd never takes it: the command is taken back and the key is as it was.
	m := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open"}, states: []api.VPNKeyReply{{State: "open"}}, cancelReply: api.VPNKeyReply{State: "cancelled"}}
	if _, err := runChange(m, api.VPNKeyRecreate, yes); err == nil || !strings.Contains(err.Error(), "did not take the command") || m.calls[len(m.calls)-1] != api.VPNKeyCancel {
		t.Fatalf("not taken: %v calls=%v", err, m.calls)
	}
	// sfvd took it but never reported: it cannot be taken back, so it is not claimed.
	n := &fakeKeyNode{start: api.VPNKeyReply{Request: "abcd1234", State: "open"}, states: []api.VPNKeyReply{{State: "open"}}, cancelReply: api.VPNKeyReply{State: "open"}}
	if _, err := runChange(n, api.VPNKeyRecreate, yes); err == nil || !strings.Contains(err.Error(), "not confirmed") || !strings.Contains(err.Error(), "did not report") {
		t.Fatalf("not reported: %v", err)
	}
}

func TestShowSaysWhatSfvdReported(t *testing.T) {
	var out bytes.Buffer
	printServerKey(&out, "jay1", api.VPNKeyReply{Online: true, Current: "kid", PublicKey: "PUB", SFVD: "0.2.0", Protocols: []string{"wireguard"}})
	printServerKey(&out, "jay2", api.VPNKeyReply{})
	printServerKey(&out, "jay3", api.VPNKeyReply{Online: true, SFVD: "0.2.0", Protocols: []string{"wireguard"}})
	s := out.String()
	for _, want := range []string{"jay1: sfvd 0.2.0, server key kid (PUB); protocols: wireguard", "jay2: sfvd is not running or not connected", "jay3: sfvd 0.2.0 holds no server key"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
}
