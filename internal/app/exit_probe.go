// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// exitProbe is what an exit check can ask: whether a service it may reach has
// a name in the cluster, and whether it takes connections.
type exitProbe struct {
	app      string
	ended    exitTaskRef
	networks map[string]string
	// targets is the Tasks of a service with the server that holds each and
	// the networks each uses.
	targets func(ctx context.Context, app, service string) ([]exitTarget, error)
	look    func(ctx context.Context, bridge, name string) (bool, error)
	connect func(ctx context.Context, owner [32]byte, q exitConnectRequest) (contract.TCPResult, error)

	mu   sync.Mutex
	seen exitSeen
}

type exitTarget struct {
	Task     exitTaskRef
	Owner    [32]byte
	Networks map[string]string
}

var errExitProbe = errors.New("an exit check has no such probe")

func (p *exitProbe) met(app, service string, ok bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case errors.Is(err, errExitDenied):
		p.seen.Denied = err.Error()
	case !ok || err != nil:
		p.seen.LastFailed = exitService{app, service}
	}
}

func (p *exitProbe) outcome() exitSeen {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen
}

// reach is the target Tasks on a network of the ended Task.
func (p *exitProbe) reach(ctx context.Context, app, service, host string) (string, string, []exitShared, []exitTarget, error) {
	app, service, err := exitName(p.app, app, service, host)
	if err != nil {
		return app, service, nil, nil, err
	}
	targets, err := p.targets(ctx, app, service)
	if err != nil {
		return app, service, nil, nil, err
	}
	var used []map[string]string
	for _, t := range targets {
		used = append(used, t.Networks)
	}
	shared, err := exitSharedNetworks(p.networks, used, app, service)
	if err != nil {
		return app, service, nil, nil, err
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(t exitTarget) bool {
		for logical := range p.networks {
			if _, ok := t.Networks[logical]; ok {
				return false
			}
		}
		return true
	})
	return app, service, shared, targets, nil
}

func (p *exitProbe) Resolve(ctx context.Context, q contract.ResolveProbe) (contract.ResolveResult, error) {
	app, service, shared, _, err := p.reach(ctx, q.App, q.Service, q.Name)
	var result contract.ResolveResult
	if err == nil {
		result, err = exitResolve(shared, func(bridge, name string) (bool, error) { return p.look(ctx, bridge, name) })
	}
	p.met(app, service, result.Found, err)
	return result, err
}

// Connect is connected if any instance it may reach takes the connection, and
// not connected only if one answered that it does not.
func (p *exitProbe) Connect(ctx context.Context, q contract.TCPProbe) (contract.TCPResult, error) {
	app, service, _, targets, err := p.reach(ctx, q.App, q.Service, q.Name)
	var result contract.TCPResult
	if err == nil {
		answered := false
		var failed error
		for _, t := range targets {
			deadline, _ := ctx.Deadline()
			r, e := p.connect(ctx, t.Owner, exitConnectRequest{Ended: p.ended, Target: t.Task, Port: q.Port, ReadBytes: q.ReadBytes, DeadlineUnixMilli: deadline.UnixMilli()})
			if e != nil {
				failed = e
				continue
			}
			answered, result = true, r
			if r.Connected {
				break
			}
		}
		if !answered {
			err = failed
		}
	}
	p.met(app, service, result.Connected, err)
	return result, err
}

func (p *exitProbe) Healthz(context.Context, contract.HTTPProbe) (contract.HTTPResult, error) {
	return contract.HTTPResult{}, errExitProbe
}
func (p *exitProbe) File(context.Context, contract.FileProbe) (contract.FileResult, error) {
	return contract.FileResult{}, errExitProbe
}
func (p *exitProbe) Exec(context.Context, contract.ExecProbe) (contract.ExecResult, error) {
	return contract.ExecResult{}, errExitProbe
}
func (p *exitProbe) Dependency(context.Context, contract.DependencyProbe) (contract.DependencyResult, error) {
	return contract.DependencyResult{}, errExitProbe
}

// exitTargets reads the Tasks of an app's service from the accepted state.
func (r *Runtime) exitTargets(v cluster.View, tenant, app, service string) ([]exitTarget, error) {
	apps, err := r.controlPolicy.Apps(v.State)
	if err != nil {
		return nil, err
	}
	e, ok := apps.Execution(tenant, app)
	if !ok {
		return nil, errors.New("no app " + app)
	}
	steps := e.Steps()
	var out []exitTarget
	for _, step := range steps {
		if step.Kind != "task" {
			continue
		}
		object := v.State.Object(step.Key)
		goal, err := schema.Decode[deployment.GoalCommand]([]byte(object.Value))
		if err != nil || !object.Present || goal.Kind != "task" {
			continue
		}
		declared, err := schema.Decode[deployment.ComposeService](goal.Config)
		if err != nil {
			return nil, err
		}
		instance, err := deployment.TaskInstanceForKey(tenant, app, step.Key, declared)
		if err != nil || instance.Service != service {
			continue
		}
		out = append(out, exitTarget{exitTaskRef{Key: step.Key, Generation: object.Generation}, goal.Owner, deployment.TaskNetworks(steps, step.Key)})
	}
	if len(out) == 0 {
		return nil, errors.New("no service " + strings.Join([]string{app, service}, "/"))
	}
	return out, nil
}

// exitLook asks this node's own DNS.
func (r *Runtime) exitLook(ctx context.Context, bridge, name string) (bool, error) {
	owner := r.dnsOwner()
	if owner == nil {
		return false, errors.New("this server has no DNS")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return owner.LookBridge(ctx, bridge, name)
}
