// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// validateUnprojected is the managed validation without the cross-module
// resource projection: the fixture registers no domain for the listener's
// host, so a ledger that holds the applied listener does not project.
func (f *backupCoreFixture) validateUnprojected(before, after state.State, cmd state.Command) error {
	stage, err := f.p.ValidateManagedStage(before, after, cmd)
	if stage == "resource-projection" {
		return nil
	}
	return err
}

// lostFixture is an app whose ingress step on node-b has a sent command, applied or
// not, after
// which node-b is no longer a member.
func lostFixture(t *testing.T, applied bool) (*backupCoreFixture, string, state.Command) {
	t.Helper()
	f := managedDNSTaskCoreFixture(t)
	const app = "first"
	gateway := gatewayPortConfiguration(false)
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{125}, 32))
	book, err := f.p.IngressManagement(f.s)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := book.NodeGateways("node-b")
	evidence := NodeGatewaysEvidence{Cluster: f.p.Cluster, Reporter: [32]byte(b.Public().(ed25519.PublicKey)), Node: "node-b", Request: "gateway-b", User: "admin", Key: f.session.Key, Epoch: f.s.ModuleEpoch(), At: 2, Previous: old.Configuration, Configuration: MergeNodeGateways(old.Configuration, &gateway.External, nil)}
	evidence.Signature = ed25519.Sign(b, NodeGatewaysEvidenceBytes(evidence))
	f.apply("gateway-b", "set-node-gateways", 0, NodeGatewaysChange{Node: "node-b", External: &gateway.External, Evidence: &evidence}, state.Applied)
	task := managedDNSTaskCoreBegin(t, f, app, "10.80.1.10", "web", func(c *deployment.Compose, ctx *deployment.PlanningContext) {
		c.Sfc.Ingress = &deployment.IngressDeclaration{Node: "node-b", Host: "app.example.test", Runtime: deployment.DefaultIngressRuntime}
		c.Sfc.Ingress.Backend.Service, c.Sfc.Ingress.Backend.Port, c.Sfc.Ingress.Backend.HealthPath = "web", 8080, "/readyz"
		ctx.Features[deployment.FeatureIngressDomainPermit], ctx.Features[deployment.FeatureIngressGatewayGrant] = true, true
		ctx.Gateways["node-b"] = gateway
	})
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	managedDNSTaskCoreSubmit(t, f, app, task, true, state.Applied)
	apps, _ := f.p.Apps(f.s)
	execution, _ := apps.Execution("tenant", app)
	at := slices.IndexFunc(execution.Steps(), func(s deployment.Step) bool { return s.Kind == "ingress" })
	if at < 0 {
		t.Fatal("the plan has no listener")
	}
	key := execution.Steps()[at].Key
	managedDNSTaskCoreProgress(t, f, app, "prepare", key, nil)
	managedDNSTaskCoreProgress(t, f, app, "send", key, nil)
	apps, _ = f.p.Apps(f.s)
	execution, _ = apps.Execution("tenant", app)
	stage, _ := execution.Stage(key)
	if stage.Command == nil {
		t.Fatal("the listener command was not sent")
	}
	if applied {
		// Applied as committed.
		s, got, err := state.ApplyTransactional(f.s, f.s.Index()+1, *stage.Command, f.validateUnprojected, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || got.Code != state.Applied {
			t.Fatal("the listener command", got, err)
		}
		f.s = s
	}
	retireForTest(t, f, "node-b")
	return f, key, *stage.Command
}

func (f *backupCoreFixture) appReport(t *testing.T, app, action, key string) state.Result {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	i, _ := apps.Inventory("tenant", app)
	execution, _ := apps.Execution("tenant", app)
	r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: execution.ActiveOperation(), Key: key, Action: action, Expected: i.Revision(), At: 10, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("lost-%d-%s", f.s.Index(), action)}
	if StageReport(r.Action) {
		r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
	}
	r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	var result state.Result
	f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.validateUnprojected, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *backupCoreFixture) applyHeld(t *testing.T, cmd state.Command) state.Result {
	t.Helper()
	s, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.validateUnprojected, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	return result
}

// The loss is recorded first: the command held back until afterwards takes no
// effect.
func TestACommandHeldPastALostListenerIsRefused(t *testing.T) {
	f, key, cmd := lostFixture(t, false)
	if got := f.appReport(t, "first", "listener-lost", key); got.Code != state.Applied {
		t.Fatal("the loss was refused", got)
	}
	if f.p.AdmitAppMutation(f.s, cmd) {
		t.Fatal("the held command is still admitted")
	}
	if got := f.applyHeld(t, cmd); got.Code == state.Applied || f.s.Object(key).Present {
		t.Fatal("the held command took effect", got)
	}
}

// The command took effect first: the loss waits until its result is collected,
// and then marks the claim.
func TestALossWaitsForTheResultOfAnAppliedCommand(t *testing.T) {
	f, key, _ := lostFixture(t, true)
	if got := f.appReport(t, "first", "listener-lost", key); got.Code == state.Applied {
		t.Fatal("the loss was recorded over an uncollected result")
	}
	if got := f.appReport(t, "first", "collect", key); got.Code != state.Applied {
		t.Fatal("collect", got)
	}
	if got := f.appReport(t, "first", "listener-lost", key); got.Code != state.Applied {
		t.Fatal("the loss was refused after the collect", got)
	}
	apps, _ := f.p.Apps(f.s)
	inventory, _ := apps.Inventory("tenant", "first")
	claims := inventory.Claims()
	at := slices.IndexFunc(claims, func(c deployment.Claim) bool { return c.Step.Key == key })
	if at < 0 || claims[at].Lost == nil {
		t.Fatal("the applied listener's claim is not marked")
	}
	execution, _ := apps.Execution("tenant", "first")
	changes, err := inventory.Changes(execution.Blueprint(), false)
	if err != nil {
		t.Fatal(err)
	}
	at = slices.IndexFunc(changes, func(c deployment.Change) bool { return c.Key == key })
	if at < 0 || changes[at].Action != "Replace" {
		t.Fatal("the next plan does not replace the lost listener", changes)
	}
}
