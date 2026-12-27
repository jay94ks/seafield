// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
	"strings"
)

type NativeRequest struct {
	Source deployment.ObjectRef
	DNS    string `json:",omitempty"`
}
type NativePermit struct {
	Native       string `json:",omitempty"`
	DNS          string `json:",omitempty"`
	Source       deployment.ObjectRef
	Owner        [32]byte
	Kind         string
	Spec         [32]byte
	MaxConsumers int
	Consumers    *network.ConsumerBudget `json:",omitempty"`
	PacketLimits *network.PacketLimits   `json:",omitempty"`
}

// listenerServing is the committed listener that answers while the step of the
// running deploy has sent no command: one kept for a later wave, or one the
// deploy replaces in a wave that has not sent it yet.
func listenerServing(stage deployment.StageRecord) (deployment.StageRecord, bool) {
	if kept, ok := stage.ListenerSource(); ok {
		return kept, true
	}
	if stage.Command != nil {
		return deployment.StageRecord{}, false
	}
	return stage.HeldSource()
}

func (p Policy) NativePermit(s state.State, caller [32]byte, r NativeRequest) (NativePermit, error) {
	if !strings.HasPrefix(r.Source.Key, "network/bridge/") && !strings.HasPrefix(r.Source.Key, "network/tun/") && !strings.HasPrefix(r.Source.Key, "network/dns/") && !strings.HasPrefix(r.Source.Key, "network/reference/") && !strings.HasPrefix(r.Source.Key, tenancy.ManagedNetworkSourcePrefix) && !strings.HasPrefix(r.Source.Key, services.ManagedDNSPrefix) && !strings.HasPrefix(r.Source.Key, "workload/volume/") && !strings.HasPrefix(r.Source.Key, "workload/task/") && !strings.HasPrefix(r.Source.Key, "ingress/app/") {
		return NativePermit{}, refusedPermit("source key is not a native resource")
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(caller) {
		return NativePermit{}, refusedPermit("caller does no work in the cluster")
	}
	o := s.Object(r.Source.Key)
	if !o.Present || r.Source.Generation != o.Generation || r.Source.Revision != o.Revision {
		return NativePermit{}, refusedPermit("object is absent or not the asked generation and revision")
	}
	if strings.HasPrefix(r.Source.Key, services.ManagedDNSPrefix) {
		return p.managedDNSNativePermit(s, caller, r)
	}
	if r.DNS != "" {
		return NativePermit{}, refusedPermit("a DNS id on a source that is not a DNS")
	}
	// Borrowed and shared with the other readers of this state: the goals'
	// consumer demands are computed once per state, not per permit.
	shared, err := p.readOnlyProjection(s)
	if err != nil {
		return NativePermit{}, err
	}
	projected := p.readProjection(*shared)
	if source, exists := projected.ManagedSources[r.Source.Key]; exists {
		return p.managedNetworkNativePermit(s, caller, r, projected, source)
	}
	goal, ok := projected.Goals[r.Source.Key]
	if !ok || goal.Bridge == nil && goal.Tunnel == nil && goal.Ingress == nil && goal.Goal.Kind != "volume" && goal.Goal.Kind != "dns" && goal.Goal.Kind != "network-ref" || !members.OwnsResource(caller, goal.Goal.Owner) || goal.Goal.Lifecycle != nil && goal.Goal.Lifecycle.Drain {
		return NativePermit{}, refusedPermit("no goal of this kind for the caller, or the goal is draining")
	}
	caller = goal.Goal.Owner
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return NativePermit{}, err
	}
	entry, ok := apps.entries[appKey(goal.Goal.Tenant, goal.Goal.App)]
	if !ok {
		return NativePermit{}, refusedPermit("no app entry")
	}
	if wave, retiring := entry.Inventory.Retirement(); retiring && !(goal.Ingress != nil && goal.Ingress.DynamicBackends && wave.Preserves(r.Source.Key)) {
		return NativePermit{}, refusedPermit("the app is retiring")
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.Status() == "Paused" || e.Status() == "Stopping" || e.Status() == "Closed" {
		return NativePermit{}, refusedPermit("no execution, or it is paused, stopping or closed")
	}
	stage, ok := e.Stage(r.Source.Key)
	if !ok {
		return NativePermit{}, refusedPermit("the execution has no stage for the source")
	}
	var result state.Result
	found := false
	if stage.Command != nil && stage.Command.Value == o.Value {
		result, found = s.LookupResult(*stage.Command)
		if stage.Result != nil {
			result, found = *stage.Result, true
		}
	} else if kept, waiting := listenerServing(stage); waiting && goal.Ingress != nil && kept.Command.Value == o.Value {
		// The committed listener keeps serving while its new step waits for
		// a surge wave.
		result, found = *kept.Result, true
	} else if goal.Ingress != nil && goal.Ingress.DynamicBackends {
		// A new rollout may not yet have collected its unchanged listener
		// Noop. Its exact retained source remains governed by the new accepted
		// plan/grant, without forging that Noop's result or another command.
		for _, claim := range entry.Inventory.Claims() {
			if claim.Removed || claim.Step.Key != r.Source.Key || claim.Command.Value != o.Value {
				continue
			}
			for _, step := range e.Steps() {
				if step.Key == r.Source.Key && step.Node == claim.Step.Node && step.Owner == claim.Step.Owner && string(step.Goal) == string(goal.Goal.Config) && strings.Join(step.Identity, "\x00") == strings.Join(goal.Goal.Follow, "\x00") {
					result, found = claim.Result, true
				}
			}
		}
	}
	if !found || result.Code != state.Applied || result.Revision != o.Revision || result.Generation != o.Generation {
		return NativePermit{}, refusedPermit("no applied result for the source command")
	}
	catalog, err := p.Catalog(s)
	if err != nil || p.authorizeAppStep(s, catalog, entry, e, r.Source.Key) != nil {
		return NativePermit{}, refusedPermit("the step is not authorized")
	}
	global, gok := projected.Resources.Quotas.Limit("", goal.Goal.Node)
	scoped, sok := projected.Resources.Quotas.Limit(goal.Goal.Tenant, goal.Goal.Node)
	if err := checkNativeLimits(goal.Goal.Tenant, goal.Goal.Node, caller, projected.Resources.Quotas, global, gok, scoped, sok); err != nil {
		return NativePermit{}, err
	}
	capacity := min(global.MaxConsumers, scoped.MaxConsumers)
	if goal.Goal.Kind == "network-ref" {
		if err := checkCurrentNetworkReference(p.Cluster, s, projected, goal); err != nil {
			return NativePermit{}, err
		}
		if err := admitIngressConsumers(projected, goal); err != nil {
			return NativePermit{}, err
		}
		return NativePermit{Source: r.Source, Owner: caller, Kind: "network-ref", Spec: sha256.Sum256(goal.Goal.Config), MaxConsumers: capacity}, nil
	}
	if goal.Goal.Kind == "dns" {
		_, rows, known := apps.NetworkDNS(caller)
		for _, row := range rows {
			if known && row.Source == r.Source && row.Config.Enabled {
				return NativePermit{Source: r.Source, Owner: caller, Kind: "dns", Spec: AppDNSNativeDigest(row), MaxConsumers: capacity}, nil
			}
		}
		return NativePermit{}, refusedPermit("no enabled DNS row for the source")
	}
	if goal.Ingress != nil {
		var declared deployment.IngressDeclaration
		if json.Unmarshal(goal.Goal.Config, &declared) != nil {
			return NativePermit{}, access.ErrDenied
		}
		if err := admitIngressConsumers(projected, goal); err != nil {
			return NativePermit{}, err
		}
		// ListenerSource copies the kept claim: take it once.
		kept, waiting := listenerServing(stage)
		if goal.Ingress.DynamicBackends {
			for _, service := range goal.Ingress.Services {
				for _, backend := range service.Backends {
					if backend.Suspended || backend.Draining {
						continue
					}
					ref := deployment.ObjectRef{Key: backend.Task, Generation: backend.Generation, Revision: backend.Revision}
					binding, exists := apps.Binding(ref)
					if !exists {
						return NativePermit{}, refusedPermit("backend %s has no binding", backend.Task)
					}
					source, exists := apps.BindingSource(binding.Digest())
					if !exists {
						return NativePermit{}, refusedPermit("backend %s has no binding source", backend.Task)
					}
					accepted := entry
					accepted.Origin, accepted.Sync = source.Origin, source.Sync
					execution := e
					var removed *deployment.Claim
					config := projected.Goals[backend.Task].Goal.Config
					if old, held := e.HeldExecution(backend.Task); held {
						execution = old
					} else if old, held := e.HeldExecutionAt(backend.Task, backend.Generation); held {
						// A surge original that still serves: its own goal.
						execution = old
						command, ok := e.IngressBackendCommand(ref)
						var original deployment.GoalCommand
						if !ok || json.Unmarshal([]byte(command.Value), &original) != nil {
							return NativePermit{}, refusedPermit("surge original %s has no recorded command", backend.Task)
						}
						config = original.Config
					} else if _, planned := e.Stage(backend.Task); waiting && !planned {
						// A kept listener still serves a Task this rollout no
						// longer has; the Task's own claim names its step.
						for _, claim := range entry.Inventory.Claims() {
							if !claim.Removed && claim.Step.Key == backend.Task && claim.Result.Generation == backend.Generation {
								removed, config = &claim, claim.Step.Goal
							}
						}
					}
					if removed != nil {
						if p.authorizeAcceptedStep(s, catalog, accepted, e.Scope().Tenant, removed.Step, removed.Step.Node) != nil {
							return NativePermit{}, refusedPermit("removed service %s is not authorized", backend.Task)
						}
					} else if p.authorizeAppSourceStep(s, catalog, accepted, execution, backend.Task) != nil {
						return NativePermit{}, refusedPermit("backend %s is not authorized", backend.Task)
					}
					if source.Sync != nil && source.Sync.Local != nil {
						var input deployment.ComposeService
						if json.Unmarshal(config, &input) != nil || p.authorizeLocalNeeds(s, catalog, source.Sync.Local, binding.Needs(), input) != nil {
							return NativePermit{}, refusedPermit("backend %s: local needs are not authorized", backend.Task)
						}
					}
				}
			}
		}
		spec := *goal.Ingress
		spec.Lifecycle = schema.Lifecycle{}
		native := ingress.ManagedNativeID(r.Source.Key, r.Source.Generation, spec)
		for _, claim := range entry.Inventory.Claims() {
			if claim.Removed || claim.Step.Key != r.Source.Key || claim.Native == "" {
				continue
			}
			if current, ok := deployment.CurrentIngressNative(claim, r.Source, o.Value); ok {
				native = current
				break
			}
			matched := false
			if waiting && *kept.Result == claim.Result && *kept.Command == claim.Command {
				native, matched = claim.Native, true
			}
			if stage.Command != nil {
				for _, step := range e.Steps() {
					if step.Key == r.Source.Key {
						if retained, ok := deployment.RetainedIngressNative(claim, step, *stage.Command, result); ok {
							native = retained
							matched = true
							break
						}
					}
				}
			}
			if claim.Result.Generation == r.Source.Generation && !matched {
				return NativePermit{}, refusedPermit("the applied claim has no native name for the listener")
			}
		}
		return NativePermit{Native: native, Source: r.Source, Owner: caller, Kind: "ingress", Spec: ingress.SpecDigest(spec), MaxConsumers: capacity}, nil
	}
	if goal.Goal.Kind == "volume" {
		material, err := p.AppVolumeMaterial(s, r.Source)
		if err != nil {
			return NativePermit{}, err
		}
		raw, _ := json.Marshal(material)
		return NativePermit{Source: r.Source, Owner: caller, Kind: "volume", Spec: sha256.Sum256(raw), MaxConsumers: capacity}, nil
	}
	if goal.Bridge != nil || goal.Tunnel != nil {
		if err := admitIngressConsumers(projected, goal); err != nil {
			return NativePermit{}, err
		}
	}
	if goal.Tunnel != nil {
		spec := *goal.Tunnel
		spec.Lifecycle = schema.Lifecycle{}
		limits, err := checkPacketLimits(goal.Goal.Tenant, goal.Goal.Node, global, scoped, nil, spec.MTU)
		if err != nil {
			return NativePermit{}, err
		}
		raw, _ := json.Marshal(spec)
		return NativePermit{Source: r.Source, Owner: caller, Kind: "tunnel", Spec: sha256.Sum256(raw), MaxConsumers: capacity, PacketLimits: &limits, Consumers: p.nativeConsumerBudget(goal.Goal.Tenant, goal.Goal.Node, caller, global, scoped)}, nil
	}
	spec := *goal.Bridge
	spec.Lifecycle = schema.Lifecycle{}
	raw, _ := json.Marshal(spec)
	return NativePermit{Source: r.Source, Owner: caller, Kind: "bridge", Spec: sha256.Sum256(raw), MaxConsumers: capacity, Consumers: p.nativeConsumerBudget(goal.Goal.Tenant, goal.Goal.Node, caller, global, scoped)}, nil
}

// refusedPermit is ErrCatalog with the check that refused, for the log of the
// server that asked.
func refusedPermit(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCatalog}, args...)...)
}
