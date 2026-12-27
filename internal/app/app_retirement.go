// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/logsub"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func (r *Runtime) retirementProgress(ctx context.Context, v cluster.View, app control.AppView, retirement deployment.RetirementView, action, key string, detail control.AppRetirementProgress) error {
	report := r.newAppProgress(v, app, action, key, nil)
	report.Operation = retirement.ID
	report.Retire = &detail
	report.AbandonedFence = action == "retire-addresses" && detail.Phase == "abandon" && r.Engine().ClusterFeatures().Has(buildinfo.AppAbandonedFenceV1)
	report.RetiredBackends = r.Engine().ClusterFeatures().Has(buildinfo.AppRetiredBackendReportV1)
	report.LateReport = action == "retire-finish" && r.Engine().ClusterFeatures().Has(buildinfo.AppSurgeLateReportV1)
	return r.sendAppProgress(ctx, report)
}
func projectionClaimRef(claim deployment.Claim) (workload.InputRef, error) {
	ref, err := projectionClaimTarget(claim)
	if err != nil || !strings.HasPrefix(claim.Native, "projection/") {
		return workload.InputRef{}, deployment.ErrInputs
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(claim.Native, "projection/"))
	if err != nil || len(raw) != 32 {
		return workload.InputRef{}, deployment.ErrInputs
	}
	copy(ref.Binding[:], raw)
	return ref, nil
}

// projectionClaimTarget is the key and generation of an inputs claim.
func projectionClaimTarget(claim deployment.Claim) (workload.InputRef, error) {
	var goal deployment.GoalCommand
	if claim.Step.Kind != "inputs" || json.Unmarshal([]byte(claim.Command.Value), &goal) != nil {
		return workload.InputRef{}, deployment.ErrInputs
	}
	ref := workload.InputRef{Key: claim.Step.Key}
	for _, dependency := range goal.Dependencies {
		if strings.HasPrefix(dependency.Key, "workload/task/") {
			if ref.Generation != 0 {
				return ref, deployment.ErrInputs
			}
			ref.Generation = dependency.Generation
		}
	}
	if ref.Generation == 0 {
		return ref, deployment.ErrInputs
	}
	return ref, nil
}

// claimProjection is the reference of an inputs claim on this server, and
// false when this server holds nothing for it. A claim of a generation a
// takeover left behind names no native, so the server's own scope names the
// binding.
func (r *Runtime) claimProjection(claim deployment.Claim) (workload.InputRef, bool, error) {
	if claim.Native != "" {
		ref, err := projectionClaimRef(claim)
		return ref, err == nil, err
	}
	target, err := projectionClaimTarget(claim)
	if err != nil {
		return workload.InputRef{}, false, err
	}
	store, err := r.appProjectionStore()
	if err != nil {
		return workload.InputRef{}, false, err
	}
	return store.Retained(target.Key, target.Generation)
}

// appKey names one app.
type appKey struct{ tenant, app string }

// heldApps is the apps whose retirement failed in this owner pass without a
// change (R18 S6d). The later owner steps leave them as the last pass left
// them: they plan neither building nor removing their Bridge or TUN.
type heldApps map[appKey]struct{}

func (h heldApps) holds(tenant, app string) bool {
	_, held := h[appKey{tenant, app}]
	return held
}

// reconcileAppRetirements runs each app's retirement step. An app whose step
// fails is held and the next app goes on, also when its report was sent and
// refused; an applied change ends the pass at once.
func (r *Runtime) reconcileAppRetirements(ctx context.Context, v cluster.View, apps control.Apps) (bool, heldApps, error) {
	var recordErrs []error
	held := heldApps{}
	for _, app := range apps.Records() {
		skip := map[string]bool{}
		at := ""
		pass := func() (bool, error) {
			at = ""
			i, ok := apps.Inventory(app.Tenant, app.App)
			if !ok {
				return false, deployment.ErrInputs
			}
			for _, claim := range i.ReadClaims() {
				if claim.Removed && claim.Step.Kind == "inputs" && claim.Step.Owner == r.Identity.Public {
					ref, held, err := r.claimProjection(claim)
					if err != nil {
						return false, err
					}
					if !held {
						continue
					}
					store, err := r.appProjectionStore()
					if err != nil {
						return false, err
					}
					if err = store.ForgetRetired(ref, apps.Bindings(), i); err != nil {
						return false, err
					}
				}
			}
			retirement, ok := i.Retirement()
			if !ok {
				return false, nil
			}
			allClosed := true
			// wait logs, once per change, what an original target waits for, so a
			// retirement that holds a name (RESOURCE_DRAINING) is never silent.
			wait := func(key, format string, args ...any) {
				reason := ""
				if format != "" {
					reason = fmt.Sprintf(format, args...)
				}
				r.noteAppWait(app, retirement.Revision, "retire/"+key, reason)
			}
			// A removed server's originals are retired by the leader once a
			// node cleanup let them go: the owner can no longer sign Gone.
			cleaned := r.controlPolicy.CleanedKey(v.State)
			abandonedHere := func(c deployment.Claim) bool {
				return c.Step.Owner != ([32]byte{}) && c.Step.Owner != r.Identity.Public && (cleaned(c.Step.Owner) || c.Lost != nil) && r.Engine().IsLeader()
			}
			orphans := apps.OrphanAddresses(v.State, app.Tenant, app.App)
			for _, target := range retirement.Targets {
				at = target.Original.Step.Key
				if skip[at] {
					allClosed = false
					continue
				}
				// A Task's retirement waits until the addresses its older
				// generations left behind are released: its reports are
				// refused while one is there (releaseOrphanAddresses).
				if left, found := orphanOf(orphans, at); found && target.Original.Step.Kind == "task" {
					allClosed = false
					wait(at, "the address %s of generation %d is not released yet", left.Address, left.Generation)
					continue
				}
				if target.Closed {
					if c := target.Original; c.Step.Kind == "task" {
						allocations, err := apps.NetworkRetirementAllocations(app.Tenant, app.App, c.Step.Key)
						if err != nil {
							return false, err
						}
						if len(allocations) != 0 {
							allClosed = false
							if abandonedHere(c) && target.Abandoned != 0 {
								reason, err := r.abandonedReleaseWaits(v, apps, allocations)
								if err != nil {
									return false, err
								}
								if reason != "" {
									wait(c.Step.Key, "%s", reason)
									continue
								}
								return true, r.retirementProgress(ctx, v, app, retirement, "retire-addresses", c.Step.Key, control.AppRetirementProgress{Phase: "abandon"})
							}
							if c.Step.Owner == r.Identity.Public {
								changed, err := r.retireNetworkAddresses(ctx, v, apps, app, retirement, c)
								if errors.Is(err, reconcile.ErrPending) {
									wait(c.Step.Key, "closed; its network addresses are not released yet")
									continue
								}
								if changed || err != nil {
									return changed, err
								}
							}
							continue
						}
					}
					// Closed with nothing left to release: clear its wait once.
					wait(target.Original.Step.Key, "")
					continue
				}
				allClosed = false
				c := target.Original
				metadata := c.Step.Kind == "delivery" && c.Step.Owner == ([32]byte{}) && r.Engine().IsLeader()
				// A replacement neither begins on a paused server's behalf nor
				// goes on there; an app taken down is not held.
				if retirement.KeepExecution && !retirement.Down {
					members, err := r.controlPolicy.Members(v.State)
					if err != nil {
						return false, err
					}
					if node := i.HeldRetirementNode(c.Step.Node, func(n string) bool { return members.Pause(n).Enabled }); node != "" {
						allClosed = false
						wait(c.Step.Key, "%s", control.PausedReason(members, node))
						continue
					}
				}
				stood := abandonedHere(c)
				abandoned := stood && !c.Step.Retain
				if !metadata && !stood && c.Step.Owner != r.Identity.Public {
					continue
				}
				if !i.CanRetire(c.Step.Key) {
					wait(c.Step.Key, "another target must retire first")
					continue
				}
				if stood && c.Step.Retain {
					// The removed owner's retain receipt is stood for by its cleanup:
					// the data stays, only the lease of the Task that used it must
					// have gone first.
					registry, err := r.controlPolicy.Volumes(v.State)
					if err != nil {
						return false, err
					}
					id := c.Step.Key[strings.LastIndex(c.Step.Key, "/")+1:]
					if row, ok := registry.Native(app.Tenant, app.App, id); ok {
						if volume, ok := registry.Volume(row.Spec.Scope); ok && len(volume.Consumers()) != 0 {
							wait(c.Step.Key, "the retained volume still has consumers")
							continue
						}
					}
					return true, r.retirementProgress(ctx, v, app, retirement, "retire-abandoned", c.Step.Key, control.AppRetirementProgress{})
				}
				if target.Superseded && abandoned {
					return true, r.retirementProgress(ctx, v, app, retirement, "retire-abandoned", c.Step.Key, control.AppRetirementProgress{})
				}
				if target.Superseded {
					changed, err := r.retireSuperseded(ctx, v, apps, app, retirement, i, c)
					if errors.Is(err, reconcile.ErrPending) {
						wait(c.Step.Key, "%v", err)
						continue
					}
					if changed || err != nil {
						return changed, err
					}
					continue
				}
				if c.Step.Retain {
					if c.Step.Kind != "volume" || r.activations == nil {
						continue
					}
					registry, err := r.controlPolicy.Volumes(v.State)
					if err != nil {
						return false, err
					}
					id := c.Step.Key[strings.LastIndex(c.Step.Key, "/")+1:]
					ready, ok := registry.Native(app.Tenant, app.App, id)
					if !ok {
						return false, volumes.ErrActivation
					}
					volume, ok := registry.Volume(ready.Spec.Scope)
					if !ok || len(volume.Consumers()) != 0 {
						wait(c.Step.Key, "the retained volume still has consumers")
						continue
					}
					if err = r.activations.RetainReady(ctx, volumes.NativeKey(ready.Spec), ready.Spec.Scope, ready.Owner); err != nil {
						return false, err
					}
					proof := deployment.RetainReceipt{Cluster: r.controlPolicy.Cluster, Retirement: retirement.ID, StopRevision: retirement.Revision, Key: c.Step.Key, Native: ready.Owner.Native, Owner: r.Identity.Public, Command: state.Digest(c.Command), Generation: c.Result.Generation, Revision: c.Result.Revision, Released: true, Stopped: true, Retained: true, Fenced: true}
					proof.Signature = ed25519.Sign(r.Identity.Private, deployment.RetainReceiptBytes(proof))
					return true, r.retirementProgress(ctx, v, app, retirement, "retire-retain", c.Step.Key, control.AppRetirementProgress{Retained: &proof})
				}
				if c.Step.Kind == "bridge" || c.Step.Kind == "network-ref" {
					changed, err := r.retireNetworkAddresses(ctx, v, apps, app, retirement, c)
					if errors.Is(err, reconcile.ErrPending) {
						wait(c.Step.Key, "its network addresses wait for their Task and DNS consumers")
						continue
					}
					if changed || err != nil {
						return changed, err
					}
				}
				for _, phase := range []string{"drain", "proof", "delete"} {
					m, exists := i.Removal(c.Step.Key, phase)
					if !exists {
						continue
					}
					if m.Result != nil {
						if m.Result.Code != state.Applied {
							return false, fmt.Errorf("original retirement %s %s rejected: %d", c.Step.Key, phase, m.Result.Code)
						}
						continue
					}
					if m.Journal.Pending == nil {
						return false, deployment.ErrInputs
					}
					detail := control.AppRetirementProgress{Phase: phase}
					if m.Dispatchable() && m.Journal.Pending.Phase == reconcile.RecoveryRequired {
						// A late commit wins over an unused explicit replay grant.
						// Missing still means Unknown, never evidence of nonexecution.
						raw, err := state.EncodeCommand(m.Command)
						if err != nil {
							return false, err
						}
						reply, err := r.appCall(ctx, "app-result", raw)
						if err != nil {
							return false, err
						}
						found, err := schema.Decode[control.AppResult](reply.Data)
						if err != nil {
							return false, err
						}
						if found.Found && found.Result != nil {
							return true, r.retirementProgress(ctx, v, app, retirement, "retire-collect", c.Step.Key, detail)
						}
					}
					if m.Dispatchable() {
						if phase == "drain" && i.ClosingLine(c.Step.Key) {
							why, err := r.lineTeardownWait(v, app.Tenant, app.App)
							if err != nil {
								return false, err
							}
							if why != "" {
								wait(c.Step.Key, "%s", why)
								break
							}
							wait(c.Step.Key, "")
						}
						if phase == "drain" && c.Step.Kind == "task" && !abandoned {
							// Prepare before stopping (Z3): the image this deploy
							// plans for the Task is on this server first.
							r.prefetchPlannedImage(ctx, apps, app, c)
							// The ingress stops sending to the Task before it stops.
							why, err := r.ingressTeardownWait(v, app.Tenant, app.App)
							if err != nil {
								return false, err
							}
							if why != "" {
								wait(c.Step.Key, "%s", why)
								break
							}
							waiting, err := r.reconcileTaskShutdown(ctx, v, apps, retirement, c)
							if waiting || err != nil {
								return waiting, err
							}
							wait(c.Step.Key, "")
						}
						if err := r.retirementProgress(ctx, v, app, retirement, "retire-send", c.Step.Key, detail); err != nil {
							return true, err
						}
						raw, err := state.EncodeCommand(m.Command)
						if err != nil {
							return true, err
						}
						reply, err := r.appCall(ctx, "app-command", raw)
						if err != nil {
							// Preserve the first dispatch failure in process diagnostics.
							// A later successful result query may clear moduleError while
							// this exact original remains uncertain. Never log its body.
							_, leader := r.Engine().Leader()
							logsub.Warnf(logsub.Engine, "original app retirement dispatch failed: key=%s phase=%s request=%s leader=%s error=%v", c.Step.Key, phase, m.Command.RequestID, leader, err)
							return true, err
						}
						if reply.Committed == nil {
							return true, errOutcomeUnknown
						}
						return true, nil
					}
					raw, err := state.EncodeCommand(m.Command)
					if err != nil {
						return false, err
					}
					reply, err := r.appCall(ctx, "app-result", raw)
					if err != nil {
						return false, err
					}
					found, err := schema.Decode[control.AppResult](reply.Data)
					if err != nil {
						return false, err
					}
					if found.Found && found.Result != nil {
						r.commandAnswered(m.Command, stepName(app, c.Step.Key))
						return true, r.retirementProgress(ctx, v, app, retirement, "retire-collect", c.Step.Key, detail)
					}
					if m.Journal.Pending.Phase == reconcile.Dispatched {
						return true, r.retirementProgress(ctx, v, app, retirement, "retire-unknown", c.Step.Key, detail)
					}
					wait(c.Step.Key, "%s is %s with no result yet", phase, retirePhaseName(m.Journal.Pending.Phase))
					r.sendCommandAgain(ctx, v.State, m.Command, stepName(app, c.Step.Key))
					break
				}
				if target.Drain == nil || target.Drain.Result == nil || target.Drain.Result.Code != state.Applied || target.Proof != nil || target.Abandoned != 0 && !abandoned {
					if target.Drain == nil {
						wait(c.Step.Key, "no drain prepared yet")
					}
					continue
				}
				goneDetail := control.AppRetirementProgress{}
				if abandoned {
					return true, r.retirementProgress(ctx, v, app, retirement, "retire-abandoned", c.Step.Key, goneDetail)
				}
				if c.Step.Kind == "network-ref" {
					if err := r.releaseAppNetworkReference(ctx, c); err != nil {
						return false, err
					}
				} else if c.Step.Kind == "dns" {
					changed, proof, err := r.retireAppDNS(ctx, v, apps, app, retirement, target)
					if changed || err != nil {
						return changed, err
					}
					goneDetail.DNS = proof
				} else if c.Step.Kind == "task" {
					if r.workload == nil {
						continue
					}
					row, err := r.workload.View(c.Step.Key)
					if errors.Is(err, storage.ErrMissing) {
						// The Task's command committed but this owner never created
						// its container (for example the image's process was refused
						// before the first native effect). Journal the retirement
						// from nothing so Gone can prove there is no container.
						row, err = reconcile.Record{Capacity: 1}, nil
					}
					if err != nil {
						return false, err
					}
					if err = r.workload.Desired(c.Step.Key, target.Drain.Result.Revision, c.Result.Generation, nil, row.Capacity); err == nil {
						err = r.workload.Step(ctx, c.Step.Key)
					}
					if err != nil {
						return false, err
					}
					if gone, err := r.workload.Gone(ctx, c.Step.Key, target.Drain.Result.Revision, c.Result.Generation); err != nil || !gone {
						return false, errors.Join(deployment.ErrInputs, err)
					}
					// The binding's source may sit at a later revision of the
					// same generation (a runtime update): look it up by
					// generation, as the leader's Gone check does.
					if ref, b, exists := apps.GenerationBinding(c.Step.Key, c.Result.Generation); exists {
						// A source still at an older revision was never carried to
						// the in-place update the claim holds; every server must
						// know how to close it (AppCarriedReleaseV1).
						carried := ref.Revision != c.Result.Revision
						if carried && !r.Engine().ClusterFeatures().Has(buildinfo.AppCarriedReleaseV1) {
							wait(c.Step.Key, "its binding waits for every server to run app-carried-release-v1")
							continue
						}
						observation, proof, err := r.CollectAppTaskClosure(ctx, control.AppBindingRequest{Task: ref, Digest: b.Digest(), Carried: carried})
						if err != nil {
							return false, err
						}
						report := r.newAppProgress(v, app, "release-inputs", c.Step.Key, &observation)
						report.Release = &control.AppBindingRelease{Digest: b.Digest(), Proof: proof, Carried: carried}
						return true, r.sendAppProgress(ctx, report)
					}
				} else if c.Step.Kind == "inputs" {
					ref, held, err := r.claimProjection(c)
					if err != nil {
						return false, err
					}
					store, err := r.appProjectionStore()
					if err != nil {
						return false, err
					}
					gone := !held
					if held {
						if gone, err = store.Gone(ref); err != nil {
							return false, err
						}
					}
					if !gone {
						if err = store.Drain(ctx, ref, target.Drain.Result.Revision); err != nil {
							return false, err
						}
						gone, err = store.Gone(ref)
					}
					if err != nil || !gone {
						return false, errors.Join(deployment.ErrInputs, err)
					}
				} else if c.Step.Kind == "ingress" {
					if r.ingress == nil {
						continue
					}
					o := v.State.Object(c.Step.Key)
					spec, err := deployment.ResolveIngress(r.controlPolicy.Cluster, c.Step.Key, o, v.State.SharedObjects())
					if err != nil {
						return false, err
					}
					if err = r.ingress.Reconcile(ctx, c.Step.Key, o.Revision, o.Generation, &spec); err != nil {
						return false, err
					}
					observed, err := r.ingress.Observe(c.Step.Key)
					if err != nil || !observed.Gone || observed.Requests != 0 {
						return false, errors.Join(deployment.ErrInputs, err)
					}
				} else if c.Step.Kind == "tunnel" {
					if r.tunnel == nil {
						continue
					}
					spec, err := deployment.ResolveTunnel(r.controlPolicy.Cluster, c.Step.Key, state.Object{Present: true, Value: c.Command.Value, Generation: c.Result.Generation, Revision: c.Result.Revision}, v.State.SharedObjects())
					if err != nil {
						return false, err
					}
					if gone, err := r.tunnel.Drain(ctx, c.Step.Key, target.Drain.Result.Revision, c.Result.Generation, spec); err != nil || !gone {
						return false, errors.Join(deployment.ErrInputs, err)
					}
				} else if c.Step.Kind == "bridge" {
					if r.network == nil {
						continue
					}
					original, err := deployment.DecodeGoalResources(r.controlPolicy.Cluster, c.Step.Key, state.Object{Present: true, Value: c.Command.Value, Generation: c.Result.Generation, Revision: c.Result.Revision})
					if err != nil || original.Bridge == nil {
						return false, deployment.ErrInputs
					}
					row, err := r.network.View(c.Step.Key)
					if err != nil {
						return false, err
					}
					if err = r.network.Desired(c.Step.Key, target.Drain.Result.Revision, c.Result.Generation, nil, row.Capacity); err == nil {
						err = r.network.Step(ctx, c.Step.Key)
					}
					if err != nil {
						return false, err
					}
					if gone, err := r.network.Gone(ctx, c.Step.Key, target.Drain.Result.Revision, c.Result.Generation, *original.Bridge); err != nil || !gone {
						return false, errors.Join(deployment.ErrInputs, err)
					}
					goneDetail.Network, err = r.appBridgeNetworkClosure(v, apps, c)
					if err != nil {
						return false, err
					}
				} else {
					continue
				}
				signature := ed25519.Sign(r.Identity.Private, schema.GoneBytes(r.controlPolicy.Cluster, c.Step.Key, c.Result.Generation, []byte(target.Drain.Command.Value)))
				goneDetail.Gone = signature
				return true, r.retirementProgress(ctx, v, app, retirement, "retire-gone", c.Step.Key, goneDetail)
			}
			at = ""
			if allClosed && !r.Engine().IsLeader() {
				wait("", "all targets closed; the leader finishes the retirement")
			}
			// A down or removal also ends only once a takeover's left-behind
			// addresses are released (releaseOrphanAddresses).
			if allClosed && r.Engine().ClusterFeatures().Has(buildinfo.AppTakeoverAddressesV1) && len(apps.OrphanAddresses(v.State, app.Tenant, app.App)) != 0 {
				wait("", "all targets closed; an address a takeover left behind is not released yet")
				allClosed = false
			}
			if allClosed && r.Engine().IsLeader() {
				return true, r.retirementProgress(ctx, v, app, retirement, "retire-finish", "", control.AppRetirementProgress{})
			}

			return false, nil
		}
		done, err := retireTargets(ctx, skip, &at, pass)
		if err != nil {
			// A report the leader refused, or whose outcome is unknown, moved
			// nothing this pass can build on: the app is held like any other
			// failed retirement and the pass goes on for the other apps and
			// the managed system sources (TUN, Bridge). Ending the pass here
			// let one app's refused retirement stop every managed source of
			// the node on each retry.
			recordErrs = append(recordErrs, fmt.Errorf("retirement %s/%s: %w", app.Tenant, app.App, err))
			held[appKey{app.Tenant, app.App}] = struct{}{}
			if !done {
				continue
			}
		}
		if done {
			return true, held, errors.Join(recordErrs...)
		}
	}
	return false, held, errors.Join(recordErrs...)
}

func retirePhaseName(p reconcile.Phase) string {
	switch p {
	case reconcile.Prepared:
		return "prepared"
	case reconcile.Dispatched:
		return "dispatched"
	case reconcile.RecoveryRequired:
		return "waiting for recovery"
	case reconcile.Retiring:
		return "retiring"
	}
	return fmt.Sprintf("phase %d", p)
}
