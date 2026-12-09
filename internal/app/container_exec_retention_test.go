// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/storage"
)

type execRetentionFixture struct {
	r       *Runtime
	session access.Session
	user    *identity.Identity
	now     time.Time
}

func newExecRetentionFixture(t *testing.T, limit int) *execRetentionFixture {
	t.Helper()
	node, _ := identity.Ephemeral()
	user, _ := identity.Ephemeral()
	t.Cleanup(func() { clear(node.Private); clear(user.Private) })
	cluster := [32]byte{31}
	session := access.Session{Schema: 1, ID: "login", Cluster: cluster, User: "alice", Credential: "user-key", AccountRevision: 1, Key: user.Public, Issuer: node.Public, IssuerEpoch: 1, IssuedAt: 1, ExpiresAt: 3601, Scopes: []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read, access.Deploy}}}}
	session.Signature = ed25519.Sign(node.Private, access.SessionBytes(session))
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &execRetentionFixture{r: &Runtime{Identity: node, reports: db, controlPolicy: control.Policy{Cluster: cluster}}, session: session, user: user, now: time.Unix(1_800_000_000, 0)}
	oldLimit, oldNow := maxUserExecRecords, userExecNow
	maxUserExecRecords, userExecNow = limit, func() time.Time { return f.now }
	t.Cleanup(func() { maxUserExecRecords, userExecNow = oldLimit, oldNow })
	return f
}

func (f *execRetentionFixture) intent(request, native string) containerops.SessionIntent {
	i := containerops.SessionIntent{Schema: 1, Request: request, User: "alice", Session: access.ExactSessionDigest(f.session), At: 2, Target: containerops.Target{Cluster: f.session.Cluster, Owner: f.r.Identity.Public, Binding: [32]byte{3}, Tenant: "tenant", App: "app", Service: "web", Node: "node-a", Instance: "workload/task/tenant/app/web", Generation: 3, Revision: 4, NativeID: native, StartedAt: "2026-01-01T00:00:00Z"}, Spec: containerops.SessionSpec{Kind: "exec", Exec: &containerops.ExecSpec{Argv: []string{"true"}}}}
	i.Signature = ed25519.Sign(f.user.Private, containerops.SessionIntentBytes(i))
	return i
}

// start reserves i and moves it to started; finish then ends it with exit.
func (f *execRetentionFixture) start(t *testing.T, i containerops.SessionIntent) error {
	t.Helper()
	receipt := containerops.ExecReceipt{Schema: 1, Intent: i.Digest(), Phase: containerops.ExecCreating}
	if _, _, err := f.r.reserveUserExec(f.session, i, receipt); err != nil {
		return err
	}
	for _, phase := range []containerops.ExecPhase{containerops.ExecCreated, containerops.ExecStartSent, containerops.ExecStarted} {
		receipt.Phase, receipt.ExecID = phase, "native-exec"
		if err := f.r.updateUserExec(i, receipt); err != nil {
			t.Fatal(err)
		}
	}
	return nil
}

func (f *execRetentionFixture) finish(t *testing.T, i containerops.SessionIntent, exit int) {
	t.Helper()
	receipt := containerops.ExecReceipt{Schema: 1, Intent: i.Digest(), ExecID: "native-exec", Phase: containerops.ExecFinished, ExitCode: &exit}
	if err := f.r.updateUserExec(i, receipt); err != nil {
		t.Fatal(err)
	}
}

func (f *execRetentionFixture) stored(i containerops.SessionIntent) bool {
	_, err := f.r.userExecRecord(i)
	return err == nil
}

// A finished exec leaves a day after it ended; asking for it then says it
// finished and its record expired. A running exec never leaves.
func TestUserExecFinishedRecordExpiresAfterADay(t *testing.T) {
	f := newExecRetentionFixture(t, 16)
	done, running := f.intent("exec-done", "native"), f.intent("exec-running", "native")
	for _, i := range []containerops.SessionIntent{done, running} {
		if err := f.start(t, i); err != nil {
			t.Fatal(err)
		}
	}
	f.finish(t, done, 7)
	f.now = f.now.Add(23 * time.Hour)
	if err := f.start(t, f.intent("exec-a", "native")); err != nil || !f.stored(done) {
		t.Fatal("finished record left before a day", err)
	}
	f.now = f.now.Add(2 * time.Hour)
	if err := f.start(t, f.intent("exec-b", "native")); err != nil {
		t.Fatal(err)
	}
	if f.stored(done) || !f.stored(running) {
		t.Fatal("expiry", f.stored(done), f.stored(running))
	}
	var expired *containerops.ExecRecordExpiredError
	if _, err := f.r.userExecStatusRecord(done); !errors.As(err, &expired) || expired.ExitCode != 7 {
		t.Fatal("expired exec status", err)
	}
	if _, err := f.r.userExecStatusRecord(f.intent("exec-never", "native")); !errors.Is(err, storage.ErrMissing) {
		t.Fatal("unknown exec reported as expired", err)
	}

	// The ID may name a new exec once its record left. The old marker
	// never drops it, and asking for it is not answered as expired.
	again := f.intent("exec-done", "native-2")
	if err := f.start(t, again); err != nil {
		t.Fatal("reuse after expiry", err)
	}
	f.now = f.now.Add(48 * time.Hour)
	if err := f.start(t, f.intent("exec-c", "native")); err != nil || !f.stored(again) {
		t.Fatal("old marker dropped a running exec", err)
	}
	if _, err := f.r.userExecStatusRecord(again); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.userExecStatusRecord(done); !errors.As(err, &expired) {
		t.Fatal("old exec answer lost", err)
	}
}

// A full store drops its oldest finished record at once; with none
// finished it refuses with the number still running.
func TestUserExecFullStoreDropsOldestFinishedOrRefuses(t *testing.T) {
	f := newExecRetentionFixture(t, 4)
	var execs []containerops.SessionIntent
	for n := range 4 {
		i := f.intent(fmt.Sprintf("exec-%d", n), "native")
		if err := f.start(t, i); err != nil {
			t.Fatal(err)
		}
		execs = append(execs, i)
	}
	var full *containerops.ExecRecordsFullError
	if err := f.start(t, f.intent("exec-x", "native")); !errors.As(err, &full) || full.Running != 4 || !errors.Is(err, containerops.ErrLimit) {
		t.Fatal("full store of running execs", err)
	}
	if code := full.SessionCode(); code != "exec-records-full:4" {
		t.Fatal(code)
	} else if back, ok := containerops.ParseExecRecordsFull(code); !ok || back.Running != 4 {
		t.Fatal("code round trip")
	}
	f.finish(t, execs[2], 0)
	f.now = f.now.Add(time.Minute)
	f.finish(t, execs[1], 0)
	if err := f.start(t, f.intent("exec-y", "native")); err != nil {
		t.Fatal("room from a finished exec", err)
	}
	if f.stored(execs[2]) || !f.stored(execs[1]) || !f.stored(execs[0]) || !f.stored(execs[3]) {
		t.Fatal("not the oldest finished one dropped")
	}
	if _, err := f.r.userExecStatusRecord(execs[2]); err == nil {
		t.Fatal("dropped exec still answers")
	}
}
