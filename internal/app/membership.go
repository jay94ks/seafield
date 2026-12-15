// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"time"

	"github.com/hashicorp/raft"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/reconcile"
)

func (r *Runtime) memberPolicy() control.Policy {
	record := r.installation.record
	return control.Policy{Cluster: record.Root.Cluster, BootstrapKey: record.Admin, TrustRoot: record.Root.TrustRoot, Genesis: record.Genesis}
}
func (r *Runtime) members(ctx context.Context, latest bool) (cluster.View, membership.Directory, error) {
	view, err := r.Engine().Read(ctx, latest)
	if err != nil {
		return view, membership.Directory{}, err
	}
	d, err := r.memberPolicy().Members(view.State)
	if err == nil {
		nodeid.Remember(view.State.Object(control.MembersKey).Revision, func() map[string]string {
			names := make(map[string]string, len(d.Entries))
			for _, e := range d.Entries {
				names[e.Peer.ID] = string(e.Peer.Name)
			}
			return names
		})
	}
	return view, d, err
}
func (r *Runtime) memberReport(ctx context.Context, view cluster.View, report control.MemberReport) error {
	report.Schema, report.Cluster, report.Reporter, report.Epoch = 1, r.installation.record.Root.Cluster, r.Identity.Public, view.State.ModuleEpoch()
	report.RootRevision = view.State.Object(control.MembersKey).Revision
	report.RequestID = memberReportRequestID(report, view.State.Index())
	report.Signature = r.sign(control.MemberReportBytes(report))
	cmd, err := report.Command()
	if err != nil {
		return err
	}
	if !r.Engine().IsLeader() {
		raw, _ := json.Marshal(report)
		reply, err := r.appCall(ctx, "member-report", raw)
		if err != nil {
			return err
		}
		if reply.Committed == nil {
			return fmt.Errorf("member report rejected: %s", committedText(reply.Committed))
		}
		return memberReportResult(reply.Committed.Result)
	}
	committed, err := r.Engine().Submit(ctx, cmd)
	if err != nil {
		return err
	}
	return memberReportResult(committed.Result)
}

// memberReportRequestID is a report's A1 request ID. A different payload/CAS
// never reuses another signed report's ID, and a resend from the same read
// (an uncertain submit) keeps it. The read's applied index is in it too: a
// refused report is itself applied, so the next read is later and the same
// report asks again instead of getting the stored refusal back. Without it
// an identical dispatch refused once (lab iwtest1, before #1607) was refused
// from the receipt on every later join, whatever the rules said by then.
func memberReportRequestID(report control.MemberReport, readIndex uint64) string {
	report.RequestID, report.Signature = "", nil
	digest := sha256.Sum256(control.MemberReportBytes(report))
	return fmt.Sprintf("member/%s/%s/%x/%d", report.Node, report.Action, digest, readIndex)
}

// errMemberReportStale: the member directory changed between the read and
// the commit (another node's report moved its root revision), so the CAS
// refused the report. Nothing was written.
var errMemberReportStale = errors.New("member report rejected: the member directory changed")

// dispatchRefused adds why a refused dispatch was refused, read again from
// the same checks on the state now, to the error the joiner gets and the
// leader's log (lab iwtest1 2026-12-05: only "the member directory
// changed" reached either).
func (r *Runtime) dispatchRefused(ctx context.Context, entry membership.Entry, index uint64, err error) error {
	if errors.Is(err, errMemberReportNotMet) {
		logsub.Warnf(logsub.Members, "members: dispatch of %s (%s) refused: %v", entry.Peer.Name, entry.Peer.ID, err)
		return err
	}
	if !errors.Is(err, errMemberReportStale) {
		return err
	}
	view, verr := r.currentView(ctx)
	if verr != nil {
		return err
	}
	why := r.controlPolicy.MemberDispatchBlocker(view.State, entry.Peer.ID, entry.Revision, entry.Job.Pending.ID, index, [32]byte(r.Identity.Public))
	if why == "" {
		why = "the checks pass now; the directory moved between the read and the commit"
	}
	logsub.Warnf(logsub.Members, "members: dispatch of %s (%s) refused: %s", entry.Peer.Name, entry.Peer.ID, why)
	return fmt.Errorf("%w: %s", err, why)
}

// errMemberReportNotMet: the directory refused the report at the revision
// it was read on, with a reason. Sending it again gets the same answer
// until the state moves.
var errMemberReportNotMet = errors.New("member report rejected")

func memberReportResult(res state.Result) error {
	switch res.Code {
	case state.Applied:
		return nil
	case state.ConditionFailed:
		return errMemberReportStale
	case state.NotMet:
		return fmt.Errorf("%w: %s", errMemberReportNotMet, res.Reason)
	}
	return fmt.Errorf("member report rejected: %d", res.Code)
}
func memberTarget(entry membership.Entry) (config.Peer, error) {
	if entry.Job.Pending == nil {
		return config.Peer{}, membership.ErrMember
	}
	var target config.Peer
	if json.Unmarshal([]byte(entry.Job.Pending.Target.Spec), &target) != nil {
		return target, membership.ErrMember
	}
	return target, nil
}
func nativeHas(c cluster.InstalledConfiguration, target config.Peer) bool {
	for _, server := range c.Configuration.Servers {
		if string(server.ID) == target.ID {
			return string(server.Address) == target.Endpoint && (server.Suffrage == raft.Voter && target.Voter || server.Suffrage == raft.Nonvoter && !target.Voter)
		}
	}
	return false
}

// nativeNamed reports whether any server in c has id, whatever its
// address or suffrage.
func nativeNamed(c cluster.InstalledConfiguration, id string) bool {
	for _, server := range c.Configuration.Servers {
		if string(server.ID) == id {
			return true
		}
	}
	return false
}

// advanceMember serializes effects locally. Only THIS invocation that commits a
// Prepared->Dispatched transition may call the SDK, once. All later invocations
// inspect the original effect and never invoke it again, even after a restart.
func (r *Runtime) advanceMember(ctx context.Context, id string, joining bool) error {
	r.member.mu.Lock()
	defer r.member.mu.Unlock()
	view, d, err := r.members(ctx, true)
	if err != nil {
		return err
	}
	entry, ok := d.Entry(id)
	if !ok {
		return membership.ErrMember
	}
	if entry.Job.Pending == nil {
		return nil
	}
	target, err := memberTarget(entry)
	if err != nil {
		return err
	}
	var nativeErr error
	if entry.Job.Pending.Phase == reconcile.Prepared {
		if entry.Phase == membership.Invited && !joining {
			return nil
		}
		if entry.Voting != nil {
			if err := r.memberPolicy().CheckVotingEffect(view.State, id); err != nil {
				return err
			}
			if entry.Phase == membership.Demoting && id == r.installation.record.Root.Self.ID {
				topology, err := d.Topology()
				if err != nil {
					return err
				}
				for _, member := range topology.Configuration().Members {
					if member.ID == id || !member.Voter || !topology.AdmitWork(member.ID) {
						continue
					}
					peer, found := d.Entry(member.ID)
					if found {
						return r.Engine().TransferLeadership(ctx, member.ID, peer.Peer.Endpoint)
					}
				}
				return errors.New("no active installed voter can receive leadership before demotion")
			}
		}
		installed, err := r.Engine().InstalledConfiguration(ctx, true)
		if err != nil {
			return err
		}
		if nativeHas(installed, target) {
			return errors.New("prepared member target already exists outside its dispatch")
		}
		if err = r.memberReport(ctx, view, control.MemberReport{Action: "dispatch", Node: id, Expected: entry.Revision, JobID: entry.Job.Pending.ID, ConfigurationIndex: installed.Index}); err != nil {
			return r.dispatchRefused(ctx, entry, installed.Index, err)
		}
		// Dispatch success grants one call here; an uncertain Submit never does.
		// This context belongs to runtime work, not the client's stream lifetime.
		if entry.Phase == membership.Demoting {
			nativeErr = r.Engine().DemoteMember(ctx, target.ID, installed.Index)
		} else {
			nativeErr = r.Engine().ChangeMember(ctx, target, installed.Index)
		}
	}
	// Success is established by actual installed bytes/index, not the SDK return.
	view, d, err = r.members(ctx, true)
	if err != nil {
		return err
	}
	entry, ok = d.Entry(id)
	if !ok || entry.Job.Pending == nil {
		return nil
	}
	installed, err := r.Engine().InstalledConfiguration(ctx, true)
	if err == nil && installed.Index > entry.BaseIndex && nativeHas(installed, target) {
		if err = r.memberReport(ctx, view, control.MemberReport{Action: "observe", Node: id, Expected: entry.Revision, JobID: entry.Job.Pending.ID, ConfigurationIndex: installed.Index, Peer: target}); err != nil || !r.Engine().IsLeader() {
			return err
		}
		// The leader publishes the configuration it just installed now,
		// before the joiner's "installed" ACK, as the 500ms member loop
		// used to on the observe commit. The member loop would publish it
		// too, but only after its minimum gap (event-wait W4), and a client
		// reading the member entry between the two would see it move.
		if view, d, err = r.members(ctx, false); err == nil {
			_ = r.syncMemberConfigurationLocked(ctx, view, d)
		}
		return nil
	}
	// A join whose result is unknown, and whose server is not in the
	// committed configuration read behind a barrier, never happened: the
	// add was conditioned on BaseIndex and is sent once. Settle it so the
	// join can be retried or the invitation cancelled (else the name and
	// every later membership change wait forever).
	if err == nil && entry.Phase == membership.Invited && entry.Job.Pending.Phase == reconcile.RecoveryRequired && installed.Index >= entry.BaseIndex && !nativeNamed(installed, target.ID) {
		return r.memberReport(ctx, view, control.MemberReport{Action: "absent", Node: id, Expected: entry.Revision, JobID: entry.Job.Pending.ID, ConfigurationIndex: installed.Index})
	}
	if entry.Job.Pending.Phase == reconcile.Dispatched {
		if reportErr := r.memberReport(ctx, view, control.MemberReport{Action: "unknown", Node: id, Expected: entry.Revision, JobID: entry.Job.Pending.ID}); reportErr != nil {
			return reportErr
		}
	}
	return fmt.Errorf("%w: native=%v; observation=%v; installed=%d; original=%d", cluster.ErrUnknown, nativeErr, err, installed.Index, entry.BaseIndex)
}

// advanceAbortJoin removes an aborting learner from Raft, then reports the
// committed configuration without it so its entry and name are forgotten.
func (r *Runtime) advanceAbortJoin(ctx context.Context, id string) error {
	r.member.mu.Lock()
	defer r.member.mu.Unlock()
	view, d, err := r.members(ctx, true)
	if err != nil {
		return err
	}
	entry, ok := d.Entry(id)
	if !ok || entry.Abort == nil {
		return nil
	}
	installed, err := r.Engine().InstalledConfiguration(ctx, true)
	if err != nil {
		return err
	}
	if nativeNamed(installed, id) {
		// The previous-index CAS keeps this to the configuration just read.
		if err := r.Engine().RemoveMember(ctx, id, installed.Index); err != nil {
			return err
		}
		if installed, err = r.Engine().InstalledConfiguration(ctx, true); err != nil {
			return err
		}
		if nativeNamed(installed, id) {
			return errors.New("still in the Raft configuration")
		}
	}
	if installed.Index <= entry.NativeIndex {
		return nil
	}
	return r.memberReport(ctx, view, control.MemberReport{Action: "join-aborted", Node: id, Expected: entry.Revision, ConfigurationIndex: installed.Index})
}

// memberStepSlow is how long one member-loop step may take before it is
// logged as holding back the steps after it.
const memberStepSlow = 45 * time.Second

func timedMemberStep(name string, step func()) {
	started := time.Now()
	// A step that never returns is reported while it still runs.
	slow := time.AfterFunc(memberStepSlow, func() {
		logsub.Infof(logsub.Members, "member loop: %s still running after %s; later steps wait", name, memberStepSlow)
	})
	step()
	if !slow.Stop() {
		logsub.Infof(logsub.Members, "member loop: %s took %s", name, time.Since(started).Round(time.Second))
	}
}
