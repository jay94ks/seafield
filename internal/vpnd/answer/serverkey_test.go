// SPDX-License-Identifier: Apache-2.0

package answer

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
)

func pubOf(b byte) (id, key string) {
	var p [32]byte
	p[0] = b
	return vpnd.KeyIDOf(p), base64.StdEncoding.EncodeToString(p[:])
}

func TestCommandLongWaitWakesAtACommand(t *testing.T) {
	k := &ServerKey{}
	first, _ := k.Command(context.Background(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	if _, err := k.Command(ctx, first.Seq); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("with nothing open the wait must run to its end: %v", err)
	}
	cancel()
	got := make(chan vpnd.CommandAnswer, 1)
	go func() { a, _ := k.Command(context.Background(), first.Seq); got <- a }()
	time.Sleep(20 * time.Millisecond)
	if err := k.Request("r1", vpnd.CmdRecreate); err != nil {
		t.Fatal(err)
	}
	select {
	case a := <-got:
		if a.Request != "r1" || a.Command != vpnd.CmdRecreate || a.Seq != first.Seq+1 {
			t.Fatalf("answer %+v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the wait did not wake")
	}
	if err := k.Request("r2", vpnd.CmdDestroy); !errors.Is(err, ErrCommandBusy) {
		t.Fatalf("a second command while one is open: %v", err)
	}
	if err := (&ServerKey{}).Request("r3", "explode"); !errors.Is(err, ErrCommandUnknown) {
		t.Fatalf("an unknown command: %v", err)
	}
}

// A command ends only when sfvd reports: the report of another command, or one
// with no command, ends nothing, and a refusal is a failure with its reason.
func TestACommandEndsOnlyWithSfvdsReport(t *testing.T) {
	k := &ServerKey{}
	_ = k.Request("r1", vpnd.CmdRecreate)
	id, key := pubOf(1)
	if err := k.Report(vpnd.Request{Request: "other", KeyID: id, Key: key}); err != nil || k.Status("r1").State != CmdOpen {
		t.Fatal("the report of another command ended it")
	}
	if err := k.Report(vpnd.Request{KeyID: id, Key: key}); err != nil || k.Status("r1").State != CmdOpen || k.Open() != "r1" {
		t.Fatal("a report of its own ended the command")
	}
	if err := k.Report(vpnd.Request{Request: "r1", KeyID: id, Key: key}); err != nil {
		t.Fatal(err)
	}
	if st := k.Status("r1"); st.State != CmdDone || st.KeyID != id || k.Open() != "" {
		t.Fatalf("after the report: %+v", st)
	}
	_ = k.Request("r2", vpnd.CmdCreate)
	_ = k.Report(vpnd.Request{Request: "r2", Failed: "the state directory is read-only"})
	if st := k.Status("r2"); st.State != CmdFailed || st.Reason != "the state directory is read-only" {
		t.Fatalf("a failure: %+v", st)
	}
	if k.Status("nobody").State != CmdUnknown {
		t.Fatal("an unknown command must say so")
	}
}

func TestReportKeepsOnlyAKeyThatNamesItself(t *testing.T) {
	k := &ServerKey{}
	id, key := pubOf(2)
	for _, bad := range []vpnd.Request{{KeyID: id, Key: "bm90IGEga2V5"}, {KeyID: "0000000000000000", Key: key}, {KeyID: id}} {
		if k.Report(bad) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if h, _ := k.Held(); h.Has {
		t.Fatal("a refused report was kept")
	}
	if err := k.Report(vpnd.Request{KeyID: id, Key: key, SFVD: "0.2.0", Protocols: []string{"wireguard"}}); err != nil {
		t.Fatal(err)
	}
	h, _ := k.Held()
	if !h.Has || h.KeyID != id || h.Key != key || h.SFVD != "0.2.0" || !k.Supports("wireguard") || k.Supports("openvpn") {
		t.Fatalf("held %+v", h)
	}
	// A report without a key is a destroyed key.
	if err := k.Report(vpnd.Request{SFVD: "0.2.0", Protocols: []string{"wireguard"}}); err != nil {
		t.Fatal(err)
	}
	if h, _ := k.Held(); h.Has || h.Key != "" {
		t.Fatalf("held %+v", h)
	}
}

func TestCancelEndsACommandSfvdHasNotTaken(t *testing.T) {
	k := &ServerKey{}
	_ = k.Request("r1", vpnd.CmdDestroy)
	if st := k.Cancel("r1"); st.State != CmdCancelled || k.Open() != "" {
		t.Fatalf("%+v", st)
	}
	_ = k.Request("r2", vpnd.CmdDestroy)
	if a, _ := k.Command(context.Background(), 0); a.Request != "r2" {
		t.Fatalf("sfvd was not handed it: %+v", a)
	}
	if st := k.Cancel("r2"); st.State != CmdOpen || k.Open() != "r2" {
		t.Fatalf("a command sfvd took was taken back: %+v", st)
	}
}

// sfvd is there while it asks; a report of a sfvd that stopped is not an
// answer. A restart of sfcd never repeats a Seq sfvd holds.
func TestAliveFollowsTheAsksAndSeqNeverRepeatsAcrossARestart(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	now := at
	k := &ServerKey{Now: func() time.Time { return now }}
	if _, alive := k.Held(); alive {
		t.Fatal("alive before any ask")
	}
	k.Touch()
	if _, alive := k.Held(); !alive {
		t.Fatal("not alive right after an ask")
	}
	now = at.Add(3 * vpnd.MaxWait)
	if _, alive := k.Held(); alive {
		t.Fatal("alive long after the last ask")
	}
	_ = k.Request("r1", vpnd.CmdDestroy)
	held, _ := k.Command(context.Background(), 0)
	fresh := &ServerKey{Now: func() time.Time { return at.Add(time.Second) }}
	_ = fresh.Request("r2", vpnd.CmdCreate)
	got, err := fresh.Command(context.Background(), held.Seq)
	if err != nil || got.Request != "r2" || got.Seq == held.Seq {
		t.Fatalf("the restarted run answered %+v (%v) to a waiter on %d", got, err, held.Seq)
	}
}

// Until sfvd reports to this run of sfcd, the answer to its ask says a report
// is wanted (sfcd restarted): without it nobody would report again and the
// entrance would look keyless until sfvd restarts.
func TestCommandAskForAReportUntilOneArrives(t *testing.T) {
	k := &ServerKey{}
	if a, _ := k.Command(context.Background(), 0); !a.Report {
		t.Fatal("a fresh run did not ask for a report")
	}
	if h, _ := k.Held(); h.Reported {
		t.Fatal("reported before any report")
	}
	id, key := pubOf(3)
	if err := k.Report(vpnd.Request{KeyID: id, Key: key}); err != nil {
		t.Fatal(err)
	}
	if a, _ := k.Command(context.Background(), 0); a.Report {
		t.Fatal("still asked after the report")
	}
	// A report with no key is still a report: "holds no key" is not "unknown".
	k2 := &ServerKey{}
	_ = k2.Report(vpnd.Request{})
	if h, _ := k2.Held(); !h.Reported || h.Has {
		t.Fatalf("%+v", h)
	}
}
