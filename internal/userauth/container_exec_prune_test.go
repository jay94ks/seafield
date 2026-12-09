// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Finished execs leave the local journal (when their exit is seen, or by
// prune), so repeated execs do not fill it; a full journal says so.
func TestContainerExecJournalDropsFinishedAndSaysWhenFull(t *testing.T) {
	home, c, session, issuer := journalFixture(t)
	at := time.Now().Unix()
	intent := func(n int) containerops.SessionIntent {
		i := containerops.SessionIntent{Schema: 1, Request: fmt.Sprintf("exec-%d", n), User: session.User, Session: access.ExactSessionDigest(session), At: at, Target: containerops.Target{Cluster: c.Cluster, Owner: issuer.Public, Binding: [32]byte{1}, Tenant: "tenant", App: "app", Service: "web", Node: "node-a", Instance: "workload/task/tenant/app/web", Generation: 2, Revision: 3, NativeID: "native", StartedAt: "2026-01-01T00:00:00Z"}, Spec: containerops.SessionSpec{Kind: "exec", Exec: &containerops.ExecSpec{Argv: []string{"true"}}}}
		i.Signature = ed25519.Sign(c.Self.Private, containerops.SessionIntentBytes(i))
		return i
	}
	exit := 0
	finished := func(i containerops.SessionIntent) containerops.ExecReceipt {
		return containerops.ExecReceipt{Schema: 1, Intent: i.Digest(), ExecID: "native-exec", Phase: containerops.ExecFinished, ExitCode: &exit}
	}
	for n := range operationLimit {
		if _, err := StageContainerExec(home, c, session, intent(n)); err != nil {
			t.Fatal(n, err)
		}
	}
	if _, err := StageContainerExec(home, c, session, intent(operationLimit)); !errors.Is(err, ErrExecJournalFull) {
		t.Fatal("full journal without its error", err)
	}

	// A running exec keeps its record; a finished one leaves.
	running := containerops.ExecReceipt{Schema: 1, Intent: intent(0).Digest(), ExecID: "native-exec", Phase: containerops.ExecStarted}
	if err := SettleContainerExec(home, c, session, intent(0), running); err == nil {
		t.Fatal("running exec settled")
	}
	if err := SettleContainerExec(home, c, session, intent(0), finished(intent(0))); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadContainerExec(home, c, session, "tenant", "app", "exec-0"); !errors.Is(err, ErrOperationMissing) {
		t.Fatal("finished exec still recorded", err)
	}
	if err := SettleContainerExec(home, c, session, intent(0), finished(intent(0))); err != nil {
		t.Fatal("settling twice", err)
	}
	if _, err := StageContainerExec(home, c, session, intent(operationLimit)); err != nil {
		t.Fatal("room after settle", err)
	}

	// Prune drops what the node reports finished and keeps the rest.
	asked := 0
	removed, kept, err := PruneContainerExecs(context.Background(), home, c, session, func(_ context.Context, i containerops.SessionIntent) (containerops.ExecStatus, error) {
		asked++
		var n int
		if _, err := fmt.Sscanf(i.Request, "exec-%d", &n); err != nil {
			t.Fatal(err)
		}
		switch {
		case n == 3:
			return containerops.ExecStatus{}, &Error{Code: "unavailable", Refusal: &api.Refusal{Code: containerops.ExecRecordExpired, Reason: "expired"}}
		case n%3 == 0:
			return containerops.ExecStatus{}, errors.New("node away")
		case n%3 == 1:
			return containerops.ExecStatus{Schema: 1, Request: i.Request, Target: i.Target, Receipt: containerops.ExecReceipt{Schema: 1, Intent: i.Digest(), ExecID: "native-exec", Phase: containerops.ExecStarted}}, nil
		}
		return containerops.ExecStatus{Schema: 1, Request: i.Request, Target: i.Target, Receipt: finished(i)}, nil
	})
	if err != nil || asked != operationLimit || removed+kept != operationLimit || removed == 0 || kept == 0 {
		t.Fatal("prune", removed, kept, asked, err)
	}
	if _, err := LoadContainerExec(home, c, session, "tenant", "app", "exec-1"); err != nil {
		t.Fatal("running exec pruned", err)
	}
	for _, gone := range []string{"exec-2", "exec-3"} {
		if _, err := LoadContainerExec(home, c, session, "tenant", "app", gone); !errors.Is(err, ErrOperationMissing) {
			t.Fatal("finished or expired exec kept", gone, err)
		}
	}
	if _, err := LoadContainerExec(home, c, session, "tenant", "app", "exec-6"); err != nil {
		t.Fatal("exec on an unreachable node dropped", err)
	}
	if err := ForgetContainerExec(home, c, session, intent(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadContainerExec(home, c, session, "tenant", "app", "exec-1"); !errors.Is(err, ErrOperationMissing) {
		t.Fatal("expired exec kept", err)
	}
}
