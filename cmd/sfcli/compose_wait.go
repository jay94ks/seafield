// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// listenerWaitsEvery is how often a deploy's wait asks which of its lines
// are not healthy yet.
const listenerWaitsEvery = 5 * time.Second

// Waiting observes the original operation. It never submits or resumes effects.
func runComposeWait(ctx context.Context, o composeOptions, tenant string, c userauth.Client, target sfcp.Peer, stored userauth.Stored, out, diagnostic io.Writer) int {
	var asked time.Time
	var told string
	// tellListeners prints why the deploy's new lines are not healthy, when
	// that changes. It only reads; a failed read says nothing.
	tellListeners := func(ctx context.Context) {
		if o.condition.value == "retired" || time.Since(asked) < listenerWaitsEvery {
			return
		}
		asked = time.Now()
		reply, err := c.AppOperation(ctx, target, stored.Session, tenant, control.AppOperationRequest{App: o.project.value, ID: o.operation.value})
		if err != nil {
			return
		}
		var lines []string
		for _, w := range reply.Operation.Waiting {
			if strings.HasPrefix(w, "listener ") {
				lines = append(lines, "waiting: "+w)
			}
		}
		if text := strings.Join(lines, "\n"); text != told {
			told = text
			if text != "" {
				fmt.Fprintln(diagnostic, text)
			}
		}
	}
	o.ended = func(ctx context.Context) string {
		reply, err := c.AppOperation(ctx, target, stored.Session, tenant, control.AppOperationRequest{App: o.project.value, ID: o.operation.value})
		if err != nil || reply.Operation.Operation == nil || reply.Operation.Operation.Reason == "" {
			return ""
		}
		return strings.Join(reply.Operation.Failures, "; ")
	}
	return waitComposeOperation(ctx, o, tenant, func(ctx context.Context) (control.AppView, bool, error) {
		// The wait can outlive the session (30 minutes for sfcli): renew it
		// a minute before it expires, as the next command would. A refused
		// renewal keeps the session; it works until it expires.
		if next, err := c.RenewNearExpiry(ctx, target, stored); err == nil {
			stored = next
		}
		tellListeners(ctx)
		return composeInventory(ctx, c, target, stored, tenant, o.project.value)
	}, out, diagnostic)
}

func waitComposeOperation(ctx context.Context, o composeOptions, tenant string, observe func(context.Context) (control.AppView, bool, error), out, diagnostic io.Writer) int {
	condition := o.condition.value
	if condition == "" {
		condition = "healthy"
	}
	// Each delay begins AFTER the completed read. A periodic ticker can retain
	// an elapsed tick during slow quorum IO and turn waiting into back-to-back
	// reads, competing with the original operation's reconciliation.
	pause := func() bool {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		}
	}
	var last *control.AppView
	var reason string
	var exitedSince time.Time
	finish := func(complete bool) int {
		code := userOutput(out, diagnostic, struct {
			Schema                            uint8
			Tenant, App, Operation, Condition string
			Complete                          bool
			Observed                          *control.AppView
		}{1, tenant, o.project.value, o.operation.value, condition, complete, last})
		if code != 0 || complete {
			return code
		}
		return failure(diagnostic, errors.New("wait deadline/cancellation; original operation and effects are unchanged"), 4)
	}
	for {
		row, exists, err := observe(ctx)
		if err != nil {
			deadline, bounded := ctx.Deadline()
			// The socket deadline and context timer have independent wakeups.
			// IO may report this exact deadline before ctx.Err is published.
			// Finish the same bounded wait; never retry an earlier IO timeout or
			// reclassify a frame/authentication refusal as a deadline.
			ownIODeadline := bounded && !time.Now().Before(deadline) &&
				(errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded))
			if ctx.Err() != nil || ownIODeadline {
				return finish(false)
			}
			if !transient(err) {
				return userFailure(diagnostic, err)
			}
			// This command is read-only. Observe the same original operation through
			// a transient election or lost relayed query response, within the caller's
			// unchanged finite deadline. Unknown here belongs to the AppPage read,
			// never to a mutation result or an authorization decision.
			// Authentication/authorization errors are terminal; never re-login
			// after a refusal or submit/resume the operation from this polling
			// path (the session is renewed ahead of its expiry in the observe).
			if !pause() {
				return finish(false)
			}
			continue
		}
		if !exists {
			return failure(diagnostic, errors.New("app not found; wait does not create or resubmit it"), 4)
		}
		last = &row
		if condition == "retired" {
			if row.Retirement == nil || row.Retirement.ID != o.operation.value {
				return failure(diagnostic, errors.New("original retirement operation is not current"), 4)
			}
			if row.Retirement.Status == "Retired" {
				return finish(true)
			}
			if text := row.Retirement.Waiting; text != reason {
				reason = text
				if text != "" {
					fmt.Fprintf(diagnostic, "waiting: %s\n", text)
				}
			}
		} else {
			if row.Operation.ID != o.operation.value || row.Retirement != nil {
				if replacingComposeWave(row, o.operation.value) {
					if text := replacementText(row); text != reason {
						reason = text
						fmt.Fprintf(diagnostic, "waiting: %s\n", text)
					}
				}
				if pendingComposeDelivery(row, o.operation.value) || replacingComposeWave(row, o.operation.value) {
					if !pause() {
						return finish(false)
					}
					continue
				}
				if o.ended != nil {
					if cause := o.ended(ctx); cause != "" {
						return failure(diagnostic, errors.New(cause), 4)
					}
				}
				return failure(diagnostic, errors.New("original deployment operation is not active"), 4)
			}
			if row.Operation.Failed || row.Operation.Status == "Failed" || row.Operation.Status == "Closed" || row.Operation.Status == "Stopping" {
				text := fmt.Sprintf("original deployment is %s", row.Operation.Status)
				if cause := composeHealthReason(row.HealthReason); cause != "" && row.Operation.Status == "Failed" {
					text += ": " + cause
				}
				return failure(diagnostic, fmt.Errorf("%s; 'sfcli op show %s' lists the steps that failed and why", text, o.operation.value), 4)
			}
			if row.Operation.Status == "Succeeded" && row.Health == "Healthy" && row.ObservedAt > 0 && row.ObservationMaxAge == control.AppObservationMaxAge {
				return finish(true)
			}
			// Say why it is not healthy yet, once per change, and stop early
			// when a Task can never start or keeps exiting: waiting the whole
			// deadline would only hide the cause. The operation is unchanged.
			if text := composeHealthReason(row.HealthReason); text != reason {
				reason = text
				if text != "" {
					fmt.Fprintf(diagnostic, "waiting: %s\n", text)
				}
			}
			if r := row.HealthReason; r != nil {
				switch {
				case r.Code == deployment.HealthTaskFailed:
					return failure(diagnostic, composeStuck(o, r), composeStuckExit)
				case r.Code == deployment.HealthTaskExited:
					if exitedSince.IsZero() {
						exitedSince = time.Now()
					} else if time.Since(exitedSince) >= composeExitedGrace {
						return failure(diagnostic, composeStuck(o, r), composeStuckExit)
					}
				default:
					exitedSince = time.Time{}
				}
			} else {
				exitedSince = time.Time{}
			}
		}
		if !pause() {
			return finish(false)
		}
	}
}

// composeExitedGrace is how long a Task may keep exiting (TASK_EXITED)
// before waiting stops; a restart policy can bring it back before then.
var composeExitedGrace = 30 * time.Second

// composeStuckExit is a known failure, not an unknown outcome (4): 'app
// deploy' must not answer it with "not finished yet; op resume continues it".
const composeStuckExit = 1

func composeHealthReason(r *deployment.HealthReason) string {
	if r == nil {
		return ""
	}
	text := r.Code
	if r.Name != "" {
		text += " " + r.Name
	}
	if r.Node != "" {
		text += " on " + r.Node
	}
	if r.Exit != nil {
		text += fmt.Sprintf(" (exit %d)", *r.Exit)
	}
	if r.Failure != "" {
		text += " (" + r.Failure + ")"
	}
	return text
}

func composeStuck(o composeOptions, r *deployment.HealthReason) error {
	what := "a task"
	if r.Name != "" {
		what = "service " + r.Name
	}
	if r.Node != "" {
		what += " on node " + r.Node
	}
	switch {
	case r.Exit != nil:
		what += fmt.Sprintf(" exited with code %d", *r.Exit)
	case r.Failure != "":
		what += " cannot start: " + r.Failure
	default:
		what += " is " + r.Code
	}
	name := r.Name
	if name == "" {
		name = "CONTAINER"
	}
	return fmt.Errorf("%s; stopped waiting (the deployment is unchanged). See 'sfcli app logs %s %s', fix app.yaml and deploy again, or 'sfcli app down %s'", what, o.project.value, name, o.project.value)
}

// A rolling replacement keeps this operation's execution while a wave
// retires the containers it replaces (AppView.Replacement with a "roll-"
// retirement). That is this deployment in progress, not another one.
func replacingComposeWave(row control.AppView, operation string) bool {
	return row.Operation.ID == operation && replacingApp(row)
}

// replacingApp reports whether what retires is the old containers of the
// running deployment, not the app.
func replacingApp(row control.AppView) bool {
	return row.Replacement != nil && row.Retirement != nil && row.Retirement.Status == "Retiring" && strings.HasPrefix(row.Retirement.ID, "roll-")
}

// replacementText says which old containers a replacement is removing, and
// the step it waits for when one is unresolved.
func replacementText(row control.AppView) string {
	r := row.Replacement
	text := fmt.Sprintf("removing the replaced containers (step %d of %d", r.Wave, r.Waves)
	if r.Node != "" {
		text += ", node " + r.Node
	}
	text += ")"
	if p := row.Retirement.Pending; p != nil {
		text += fmt.Sprintf(": %s of %s has no result yet", p.Phase, p.Key)
	}
	return text
}

// Only an accepted current transition selects a future execution. A queued
// candidate or another retirement never authorizes waiting for this ID.
func pendingComposeDelivery(row control.AppView, operation string) bool {
	if row.CD == nil || row.CD.Transition == nil {
		return false
	}
	t := row.CD.Transition
	return t.Selection.Operation == operation && (t.Mode == deployment.DeliveryUpdate || t.Mode == deployment.DeliveryRecover) &&
		(t.Phase == "retiring" || t.Phase == "ready" || t.Phase == "applying") && (row.Retirement == nil || row.Retirement.ID == operation)
}
