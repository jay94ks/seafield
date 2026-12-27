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
	"github.com/jay94ks/seafield/internal/logsub"
)

func (r *Runtime) projectManagedDNS(ctx context.Context, v cluster.View) (bool, error) {
	if r.network == nil {
		return false, nil
	}
	updates, err := r.controlPolicy.ManagedDNSUpdates(v.State, r.Identity.Public, r.Engine().ClusterFeatures().Has(buildinfo.NetworkLeaveDNSV1))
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
	r.noteNetworkDNSReport(report, reply.Committed)
	switch reply.Committed.Result.Code {
	case state.Applied, state.ConditionFailed:
		// This is derived metadata, never a native effect or new Task. A CAS
		// loser simply re-reads the current root; an unknown reply likewise
		// cannot cause native dispatch or a second consumer allocation here.
		return nil
	default:
		return fmt.Errorf("network DNS progress rejected: %s", committedText(reply.Committed))
	}
}

// noteNetworkDNSReport says why the leader refused a report of a network's
// DNS view: once when the reports of that network start being refused or the
// reason changes, and once when one is accepted again.
func (r *Runtime) noteNetworkDNSReport(report control.NetworkDNSProgress, c *cluster.Committed) {
	key := report.Source.Key
	if c.Result.Code == state.Applied {
		if _, was := r.dnsRefused.LoadAndDelete(key); was {
			logsub.Infof(logsub.Network, "network-dns report of %s accepted again (apps revision %d)", key, report.RootRevision)
		}
		return
	}
	if old, was := r.dnsRefused.Swap(key, c.Result.Code); was && old == c.Result.Code {
		return
	}
	logsub.Infof(logsub.Network, "network-dns report of %s refused: %s; reporter=%x source revision %d, apps revision %d", key, committedText(c), report.Reporter[:8], report.Source.Revision, report.RootRevision)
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
