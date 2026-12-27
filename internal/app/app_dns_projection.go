// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// dnsProjected is what a managed DNS projection read.
type dnsProjected struct {
	engine  *cluster.Engine
	objects state.ObjectsID
	epoch   uint64
	leaving bool
}

// dnsUpdates returns compute's reports, without calling it while read is what
// last gave none.
func (r *Runtime) dnsUpdates(read dnsProjected, compute func() ([]control.NetworkDNSProgress, error)) ([]control.NetworkDNSProgress, error) {
	if r.dnsNothingToProject == read {
		return nil, nil
	}
	updates, err := compute()
	if err == nil && len(updates) == 0 {
		r.dnsNothingToProject = read
	}
	return updates, err
}

func (r *Runtime) projectManagedDNS(ctx context.Context, v cluster.View) (bool, error) {
	if r.network == nil {
		return false, nil
	}
	// The reports are a function of the state and of the leave feature: a
	// state that had none needs no second projection.
	read := dnsProjected{engine: r.Engine(), objects: v.State.ObjectsID(), epoch: v.State.ModuleEpoch(), leaving: r.Engine().ClusterFeatures().Has(buildinfo.NetworkLeaveDNSV1)}
	updates, err := r.dnsUpdates(read, func() ([]control.NetworkDNSProgress, error) {
		return r.controlPolicy.ManagedDNSUpdates(v.State, r.Identity.Public, read.leaving)
	})
	if err != nil || len(updates) == 0 {
		return false, err
	}
	// One whole logical network per original snapshot/root CAS. A subsequent
	// controller pass re-reads the root before considering another network.
	// One report a pass; a refused one does not hold the others.
	id := func(i int) (string, string) {
		u := updates[i]
		return fmt.Sprintf("%s/%s/%d", u.Kind, u.Source.Key, u.Source.Generation), fmt.Sprintf("%d/%d/%x", u.Source.Revision, u.Expected, u.Digest)
	}
	i := r.dnsUpdateReports.order(len(updates), id)[0]
	err = r.sendNetworkDNSProgress(ctx, updates[i])
	key, mark := id(i)
	r.dnsUpdateReports.sent(key, mark, err)
	return true, err
}

func (r *Runtime) sendNetworkDNSProgress(ctx context.Context, report control.NetworkDNSProgress) error {
	report.Reporter = r.commandIdentity().Public
	report.Signature = r.sign(control.NetworkDNSProgressBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	reply, err := r.appCall(ctx, "network-dns-progress", raw)
	if err != nil {
		return err
	}
	if reply.Committed == nil {
		return fmt.Errorf("network DNS progress has no original commit result")
	}
	switch reply.Committed.Result.Code {
	case state.Applied, state.ConditionFailed:
		// The next round reads a state that has this report's result; a
		// follower's earlier state would propose the same report again.
		if _, err := r.Engine().ReadAtLeast(ctx, reply.CommandIndex); err != nil {
			return err
		}
		// This is derived metadata, never a native effect or new Task. A CAS
		// loser simply re-reads the current root; an unknown reply likewise
		// cannot cause native dispatch or a second consumer allocation here.
		return nil
	default:
		return fmt.Errorf("network DNS progress rejected: %s", committedText(reply.Committed))
	}
}

// DNS projection joins the same app report/FSM path before workload native
// activation. It publishes committed configuration, never a socket/Ready fact.
func (r *Runtime) projectAppDNS(ctx context.Context, v cluster.View, apps control.Apps, projection control.ResourceProjection) (bool, error) {
	if r.network == nil {
		return false, nil
	}
	type projected struct {
		app control.AppView
		key string
	}
	var due []projected
	var failed error
	for _, app := range apps.Records() {
		i, found := apps.Inventory(app.Tenant, app.App)
		if !found {
			continue
		}
		if _, retiring := i.Retirement(); retiring {
			continue
		}
		e, active := i.Execution()
		if !active || e.Status() == "Paused" || e.Status() == "Stopping" || e.Status() == "Closed" || e.Status() == "Failed" {
			continue
		}
		for _, step := range e.Steps() {
			if step.Kind != "dns" || step.Owner != r.Identity.Public {
				continue
			}
			stage, found := e.Stage(step.Key)
			if !found || stage.Result == nil || stage.Result.Code != state.Applied {
				continue
			}
			changed, err := apps.DNSProjectionNeeded(v.State, projection, app.Tenant, app.App, step.Key)
			if err != nil {
				failed = errors.Join(failed, fmt.Errorf("app %s/%s dns %s: %w", app.Tenant, app.App, step.Key, err))
				continue
			}
			if changed {
				due = append(due, projected{app, step.Key})
			}
		}
	}
	if len(due) == 0 {
		return false, failed
	}
	id := func(i int) (string, string) {
		return due[i].app.Tenant + "/" + due[i].app.App + "/" + due[i].key, fmt.Sprint(due[i].app.Revision)
	}
	i := r.dnsProjectReports.order(len(due), id)[0]
	err := r.appProgress(ctx, v, due[i].app, "project-dns", due[i].key, nil)
	key, mark := id(i)
	r.dnsProjectReports.sent(key, mark, err)
	return true, errors.Join(failed, err)
}
