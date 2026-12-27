// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodearchive"
)

// standbySwitchPoll is how often a node that leaves standby looks at its own
// applied state for the switch it proposed.
const standbySwitchPoll = 100 * time.Millisecond

// recordStandby proposes phase (control.StandbyWaiting or StandbySwitched) as
// this member's signed report: the leader submits it, a follower forwards it.
// The result is the reducer's answer for the state this node read.
func (r *Runtime) recordStandby(ctx context.Context, phase string) error {
	e := r.Engine()
	v, err := e.Read(ctx, false)
	if err != nil {
		return err
	}
	report := control.StandbyReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: e.ObservedNodeID(), Key: r.Identity.Public, Phase: phase, RootRevision: control.StandbyRevision(v.State), Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
	report.Signature = r.sign(control.StandbyReportBytes(report))
	var result *state.Result
	if e.IsLeader() {
		cmd, err := report.Command()
		if err != nil {
			return err
		}
		committed, err := e.Submit(ctx, cmd)
		if err != nil {
			return err
		}
		result = &committed.Result
	} else {
		raw, _ := json.Marshal(report)
		reply, err := r.appCall(ctx, "standby-report", raw)
		if err != nil {
			return err
		}
		if reply.Committed == nil {
			return errors.New("the leader did not answer the standby report")
		}
		result = &reply.Committed.Result
	}
	if result.Code != state.Applied {
		// Another node recorded it first: that is the record wanted.
		if now, err := r.standbyPhase(ctx); err == nil && now == phase {
			return nil
		}
		return fmt.Errorf("the cluster did not take the %s record: %v", phase, result.Code)
	}
	return nil
}

// standbyPhase is the phase this node's applied state holds.
func (r *Runtime) standbyPhase(ctx context.Context) (string, error) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return "", err
	}
	return r.controlPolicy.StandbyPhase(v.State)
}

// switchCluster waits, without a limit, until this node's applied state says
// the cluster is no longer waiting, proposing the switch itself if it still
// does. A cluster that never waited has nothing to record, but an empty record
// counts as "never waited" only when this node's applied state is far enough
// along to hold the record if there were one: the node is listed as a member
// and its installation is recorded (the cluster is written waiting while its
// first node is alone, before any other member, and after that node's own
// installation). Until then the node waits on, as it does for waiting.
func (r *Runtime) switchCluster(ctx context.Context) error {
	entered := false
	began := time.Now()
	proposed := time.Time{}
	tick := time.NewTicker(standbySwitchPoll)
	defer tick.Stop()
	for {
		phase, current, err := r.standbyPhaseAt(ctx)
		switch {
		case err != nil:
			logsub.Changed(logsub.Members, "standby/phase", "standby: this node cannot read the cluster's standby record yet, so it cannot start: %v", err)
		case !phaseSettled(phase, current):
			logsub.Changed(logsub.Members, "standby/phase", "standby: this node's state does not yet show whether the cluster waited (it is not listed as a member of its own state, or its installation is not recorded): waiting")
		case phase != control.StandbyWaiting:
			logsub.ClearChanged(logsub.Members, "standby/phase")
			if entered {
				logsub.Infof(logsub.Members, "standby: the switch is recorded in the cluster after %s, starting without standby", time.Since(began).Round(time.Millisecond))
			}
			return nil
		case time.Since(proposed) > 2*time.Second:
			logsub.ClearChanged(logsub.Members, "standby/phase")
			if !entered {
				logsub.Infof(logsub.Members, "standby: this node leaves standby. It records the switch in the cluster first and starts nothing until its own state says so; this needs a leader")
				entered = true
			}
			proposed = time.Now()
			if err = r.recordStandby(ctx, control.StandbySwitched); err != nil {
				logsub.Changed(logsub.Members, "standby/switch", "standby: the switch is not recorded yet: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// phaseSettled says whether phase, as read, can be trusted: a record that is
// there is the cluster's word; an empty one only when the state is current.
func phaseSettled(phase string, current bool) bool { return phase != "" || current }

// standbyPhaseAt is the phase of this node's applied state and whether that
// state is current enough to say "no record" (see switchCluster).
func (r *Runtime) standbyPhaseAt(ctx context.Context) (string, bool, error) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return "", false, err
	}
	phase, err := r.controlPolicy.StandbyPhase(v.State)
	if err != nil {
		return "", false, err
	}
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return "", false, err
	}
	_, listed := d.Entry(r.Engine().ObservedNodeID())
	installed := false
	if rec, err := bootstrap.Read(r.installation.config); err == nil {
		installed = rec.Root.Installed.Index != 0
	}
	return phase, listed && installed, nil
}

// LeaveStandby is what a node does before its first start without standby: if
// its cutover marker says "open" it starts as a standby once more, records
// the switch in the cluster (control.StandbySwitched) and waits until its own
// applied state holds it, then stops again, so that no interface, container or
// listener exists anywhere while a whole replacement is still allowed. A node
// that is in standby, never was, or has switched already does nothing.
func LeaveStandby(ctx context.Context, c config.Node) error {
	if c.Standby {
		return nil
	}
	switch got, err := nodearchive.ReadCutover(c.Node.StateDir); {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("the cutover marker of %s cannot be read, so the switch cannot be judged: %w", c.Node.StateDir, err)
	case got != nodearchive.CutoverOpen:
		return nil
	}
	c.Standby = true
	r, err := OpenContext(ctx, c)
	if err != nil {
		return err
	}
	if _, err = r.ResumeInstallation(ctx); err == nil {
		err = r.switchCluster(ctx)
	}
	return errors.Join(err, r.Close())
}
