// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
)

// A leader that never answers must not hold a managed pass: the call ends at
// its deadline, the error names the stage and the leader the node believed in,
// and the pass goes on to its next call.
func TestBoundedAppCallEndsWhenTheLeaderNeverAnswers(t *testing.T) {
	never := func(ctx context.Context, step func(stage, leader string)) (cluster.ManagementReply, error) {
		step("find the leader's peer", "node-0")
		step("call the leader", "peer at 10.0.0.1:7000 (node node-0)")
		<-ctx.Done()
		return cluster.ManagementReply{}, ctx.Err()
	}
	start := time.Now()
	var failed, finished int
	for _, key := range []string{"ingress-a", "ingress-b", "ingress-c"} { // the pass: one call per key
		_, err := boundedAppCall(context.Background(), 50*time.Millisecond, "app-native-permit", never)
		if !errors.Is(err, errAppCallTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(key, "not a timeout", err)
		}
		if !strings.Contains(err.Error(), `"call the leader"`) || !strings.Contains(err.Error(), "node node-0") {
			t.Fatal(key, "the error does not say where it stopped", err)
		}
		failed++
		finished++
	}
	if failed != 3 || finished != 3 || time.Since(start) > 5*time.Second {
		t.Fatal("the pass did not finish all its calls", failed, finished, time.Since(start))
	}
}

// The caller's own cancellation is not a timeout, and a call that finishes
// returns its reply.
func TestBoundedAppCallLeavesOtherEndingsAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := boundedAppCall(ctx, time.Minute, "m", func(ctx context.Context, _ func(string, string)) (cluster.ManagementReply, error) {
		return cluster.ManagementReply{}, ctx.Err()
	})
	if err == nil || errors.Is(err, errAppCallTimeout) {
		t.Fatal("a cancelled caller was reported as a timeout", err)
	}
	reply, err := boundedAppCall(context.Background(), time.Minute, "m", func(context.Context, func(string, string)) (cluster.ManagementReply, error) {
		return cluster.ManagementReply{Code: "ok"}, nil
	})
	if err != nil || reply.Code != "ok" {
		t.Fatal("a finished call lost its reply", reply, err)
	}
	boom := errors.New("refused")
	if _, err = boundedAppCall(context.Background(), time.Minute, "m", func(context.Context, func(string, string)) (cluster.ManagementReply, error) {
		return cluster.ManagementReply{}, boom
	}); !errors.Is(err, boom) || errors.Is(err, errAppCallTimeout) {
		t.Fatal("a refusal was changed", err)
	}
}

// One dead leader costs a pass about one deadline, not one per app: after the
// first timeout the rest of the pass to that leader and term fail at once. A
// new leader or term starts closed, and a call that does not go to a leader
// is never refused.
func TestAppCallBreakerBoundsAPassToOneDeadline(t *testing.T) {
	var b appCallBreaker
	var asked int
	dead := func(ctx context.Context, step func(stage, leader string)) (cluster.ManagementReply, error) {
		asked++
		step("call the leader", "node-0")
		<-ctx.Done()
		return cluster.ManagementReply{}, ctx.Err()
	}
	ok := func(context.Context, func(string, string)) (cluster.ManagementReply, error) {
		asked++
		return cluster.ManagementReply{Code: "ok"}, nil
	}
	leader := appBreakerKey{"node-0", 7}
	start := time.Now()
	for app := 0; app < 20; app++ {
		_, err := b.run(context.Background(), leader, true, 200*time.Millisecond, "app-native-permit", dead)
		if !errors.Is(err, errAppCallTimeout) {
			t.Fatal("app", app, "not a timeout", err)
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatal("20 apps with a dead leader took", took)
	}
	if asked != 1 {
		t.Fatal("the breaker let", asked, "calls reach the dead leader, want 1")
	}
	// A new term, or a new leader, goes through.
	for _, k := range []appBreakerKey{{"node-0", 8}, {"node-2", 7}} {
		if reply, err := b.run(context.Background(), k, true, time.Second, "app-native-permit", ok); err != nil || reply.Code != "ok" {
			t.Fatal("a changed leader or term was refused", k, err)
		}
	}
	// A call that does not go to a leader (this node leads) is never refused.
	if _, err := b.run(context.Background(), leader, false, time.Second, "app-native-permit", ok); err != nil {
		t.Fatal("a call on the leading node was refused", err)
	}
	// The breaker closes by itself after its cooloff.
	b.mu.Lock()
	b.at = time.Now().Add(-2 * appBreakerCooloff)
	b.key, b.tripped = leader, true
	b.mu.Unlock()
	if _, err := b.run(context.Background(), leader, true, time.Second, "app-native-permit", ok); err != nil {
		t.Fatal("the breaker did not close after its cooloff", err)
	}
}
