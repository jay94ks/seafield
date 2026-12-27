// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/wait"
)

// dnsPendingRecheck is how soon the DNS loop looks again at a view that is
// not ready yet.
const dnsPendingRecheck = time.Second

// networkDNSLoop publishes the managed DNS views and applies them to this
// node's DNS owners, on its own loop: a network answers no query while its
// view lags, and the managed pass can be held for minutes by container stops
// or end early on a refused app step. While the ingress blocks are not applied
// it does nothing, like the managed pass.
func (r *Runtime) networkDNSLoop() *wait.Loop {
	// settled is the state the last round left nothing to do at. A wake for a
	// Raft change that finds the same state is not a round. Every other wake
	// is one: an engine restart, a stopped container, the end of a node pause
	// or a new leader leaves the state as it was.
	var settled struct {
		engine       *cluster.Engine
		index, epoch uint64
		at           time.Time
	}
	return r.permitLoop("network-dns", wait.Step{Name: "network-dns",
		On:    []wait.Source{wait.On(wait.Wake, wakeRaftObjects, wakeModulesKey), wait.On(wait.Leader), wait.On(wait.Contact)},
		Drift: managedEvery,
		Run: func(ctx context.Context) (wait.Result, error) {
			if r.ingressBlocksFailed.Load() {
				return wait.Result{Next: time.Now().Add(blocksHeldRecheck)}, nil
			}
			v, err := r.Engine().Read(ctx, false)
			if err != nil {
				return wait.Result{}, err
			}
			engine := r.Engine()
			if dnsRaftOnly(wait.Why(ctx)) && engine == settled.engine && v.State.Index() == settled.index && v.State.ModuleEpoch() == settled.epoch && time.Since(settled.at) < managedEvery {
				return wait.Result{Next: settled.at.Add(managedEvery)}, nil
			}
			settled.engine = nil
			// A refused publication does not hold the owners back.
			changed, publishErr := r.projectManagedDNS(ctx, v)
			if changed && publishErr == nil {
				return wait.Result{Next: time.Now()}, nil
			}
			apps, err := r.controlPolicy.ReadApps(v.State)
			if err != nil {
				return wait.Result{}, errors.Join(publishErr, err)
			}
			_, err = r.reconcileAppDNS(ctx, v, apps, true)
			next := wait.Result{Next: time.Now().Add(managedEvery)}
			clean := err == nil && publishErr == nil && !changed
			// A retired address waits for its DNS answers to expire.
			if owner := r.dnsOwner(); owner != nil {
				if hold, ok := owner.NextHold(); ok && hold < managedEvery {
					next.Next, clean = time.Now().Add(hold+100*time.Millisecond), false
				}
			}
			if clean {
				settled.engine, settled.index, settled.epoch, settled.at = engine, v.State.Index(), v.State.ModuleEpoch(), time.Now()
			}
			if errors.Is(err, reconcile.ErrPending) {
				next.Next = time.Now().Add(dnsPendingRecheck)
				err = nil
			}
			return next, errors.Join(publishErr, err)
		}})
}

// dnsRaftOnly reports whether a run's one reason is a committed Raft change.
func dnsRaftOnly(why []string) bool {
	return len(why) == 1 && why[0] == string(wait.Wake)+":"+wakeRaftObjects
}
