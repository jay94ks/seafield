// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func exitCheck() Check {
	actions := exitActions
	return Check{ID: "after", Phase: contract.Exit, Template: Template{Script: "custom"}, Actions: &actions}
}

func exitProgram(web ...Check) Program {
	return Program{Scripts: map[string]Script{"custom": {Source: "package checker\n"}}, Services: map[string][]Check{"web": web}}
}

func TestExitCheckIsKeptApartFromTheChecksOfARunningContainer(t *testing.T) {
	p := exitProgram(exitCheck(), Check{ID: "http", Phase: contract.Readiness, Template: Template{Builtin: "healthz", Parameters: json.RawMessage(`{"path":"/","port":8080}`)}})
	resolved, err := ResolveProgram("tenant", p, nil, programDefaults(), 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Services["web"]) != 1 || resolved.Services["web"][0].ID != "http" || resolved.Exit["web"].ID != "after" || resolved.Exit["web"].Timing.IntervalMS != 30000 || !p.HasExit() {
		t.Fatal(resolved)
	}
	without := exitProgram(p.Services["web"][1])
	resolved, err = ResolveProgram("tenant", without, nil, programDefaults(), 2000)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(resolved)
	if without.HasExit() || bytes.Contains(raw, []byte(`"Exit"`)) || bytes.Contains(raw, []byte(`on_ready`)) {
		t.Fatal("a program without an exit check changed", string(raw))
	}
}

func TestExitCheckRefusesWhatItDoesNotTake(t *testing.T) {
	retries := uint32(1)
	for name, change := range map[string]func(*Check){
		"no actions":       func(c *Check) { c.Actions = nil },
		"other actions":    func(c *Check) { c.Actions.OnStop = RestartContainer },
		"liveness actions": func(c *Check) { c.Actions.OnDead = RestartContainer },
		"builtin":          func(c *Check) { c.Template = Template{Builtin: "docker_health"} },
		"retries":          func(c *Check) { c.Retries = &retries },
		"start period":     func(c *Check) { c.StartPeriod = "10s" },
		"short interval":   func(c *Check) { c.Interval = "4s" },
	} {
		c := exitCheck()
		change(&c)
		if _, err := CheckProgram(exitProgram(c), programDefaults(), 2000); err == nil {
			t.Fatal("accepted", name)
		}
	}
	second := exitCheck()
	second.ID = "again"
	if _, err := CheckProgram(exitProgram(exitCheck(), second), programDefaults(), 2000); err == nil {
		t.Fatal("two exit checks on one service")
	}
	appWide := exitProgram()
	appWide.Checks = []Check{exitCheck()}
	if _, err := CheckProgram(appWide, programDefaults(), 2000); err == nil {
		t.Fatal("an app-wide exit check")
	}
	liveness := Check{ID: "live", Phase: contract.Liveness, Template: Template{Script: "custom"}, Actions: &ActionPolicy{OnStop: KeepContainer}}
	if _, err := CheckProgram(exitProgram(liveness), programDefaults(), 2000); err == nil {
		t.Fatal("exit answers on a liveness check")
	}
}

type exitProbe struct {
	contract.Probe
	connected []contract.TCPProbe
}

func (p *exitProbe) Connect(_ context.Context, q contract.TCPProbe) (contract.TCPResult, error) {
	p.connected = append(p.connected, q)
	return contract.TCPResult{Connected: true}, nil
}

func (p *exitProbe) Resolve(context.Context, contract.ResolveProbe) (contract.ResolveResult, error) {
	return contract.ResolveResult{Found: true}, nil
}

func TestExitCheckProbesOnlyResolveAndConnect(t *testing.T) {
	policy := TenantPolicy{Tenant: "tenant", Revision: 1, Enabled: true, SourceBytes: 1024,
		Execution: ExecutionPolicy{MaxConcurrent: 1, TimeoutMS: 2000, MemoryBytes: 32 << 20, OutputBytes: 4096, ProbeBytes: 4096,
			Capabilities: []string{"connect", "exit-connect", "exit-resolve", "file", "healthz"}}}
	request := contract.Request{Schema: contract.Schema, RunID: strings.Repeat("a", 64), Cluster: strings.Repeat("b", 64), Tenant: "tenant", App: "web", Checker: "after",
		SourceDigest: strings.Repeat("c", 64), Phase: contract.Exit, DeadlineUnixMilli: time.Now().Add(time.Minute).UnixMilli(),
		Targets: []contract.Target{{Service: "server", TaskKey: "task", NativeID: "native", Owner: strings.Repeat("d", 64), OwnerBoot: strings.Repeat("e", 64), Generation: 1, Revision: 1}},
		Exit:    &contract.ExitFacts{Code: 1, Attempt: 2, FirstExitAtMilli: 1}}
	native := &exitProbe{}
	probe, err := GuardProbe(context.Background(), request, policy, native)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := probe.Connect(ctx, contract.TCPProbe{App: "data", Service: "postgres", Port: 5432}); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.(contract.Resolver).Resolve(ctx, contract.ResolveProbe{Name: "postgres.data.prod.tenant.sfc.test"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []contract.TCPProbe{{Port: 80}, {Name: "a.b", Service: "x", Port: 80}, {App: "data", Port: 80}} {
		if _, err := probe.Connect(ctx, q); err == nil {
			t.Fatal("accepted", q)
		}
	}
	if _, err := probe.Healthz(ctx, contract.HTTPProbe{Service: "server", Port: 80, Path: "/"}); err == nil {
		t.Fatal("healthz of an ended container")
	}
	if _, err := probe.File(ctx, contract.FileProbe{Service: "server", Path: "/a", Kind: "any"}); err == nil {
		t.Fatal("file of an ended container")
	}
	// Each probe has its own capability; a running container's is not one.
	policy.Execution.Capabilities = []string{"connect"}
	probe, _ = GuardProbe(ctx, request, policy, native)
	if _, err := probe.Connect(ctx, contract.TCPProbe{Service: "postgres", Port: 5432}); err == nil {
		t.Fatal("connect without exit-connect")
	}
	if _, err := probe.(contract.Resolver).Resolve(ctx, contract.ResolveProbe{Service: "postgres"}); err == nil {
		t.Fatal("resolve without exit-resolve")
	}
	// Outside an exit check the other app and the name are not offered.
	request.Phase, request.Exit = contract.Liveness, nil
	probe, _ = GuardProbe(ctx, request, policy, native)
	if _, err := probe.Connect(ctx, contract.TCPProbe{App: "data", Service: "server", Port: 80}); err == nil {
		t.Fatal("another app outside exit")
	}
	if len(native.connected) != 1 {
		t.Fatal(native.connected)
	}
}

func TestExitRequestCarriesItsFacts(t *testing.T) {
	r := contract.Request{Schema: contract.Schema, Phase: contract.Exit, Exit: &contract.ExitFacts{Attempt: 3, FirstExitAtMilli: 1}}
	if ValidateRequest(r) == nil {
		t.Fatal("asked after the last start")
	}
	out := javaScriptRequest(contract.Request{Phase: contract.Exit, Exit: &contract.ExitFacts{Code: 137, OOMKilled: true}})
	raw, _ := json.Marshal(out)
	if !bytes.Contains(raw, []byte(`"exit":{"code":137,"oomKilled":true`)) {
		t.Fatal(string(raw))
	}
}
