// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// TaskIdentityResource is the resource a Task's native identity (name and
// org.sfc.spec label) is derived from: the spec without its extra network
// attachments. Those can then change in place under the same container. A
// Task with no extra attachments keeps its original bytes and identity.
func TaskIdentityResource(r reconcile.Resource) reconcile.Resource {
	s, err := DecodeContainer(r.Spec)
	if err != nil {
		return r
	}
	return taskIdentity(r, s)
}

// taskIdentity is TaskIdentityResource over an already decoded spec, for
// callers inside DecodeContainer's own validation.
func taskIdentity(r reconcile.Resource, s ContainerSpec) reconcile.Resource {
	if len(s.Attachments) == 0 && s.Created == nil {
		return r
	}
	s = s.creation()
	s.Attachments = nil
	raw, err := json.Marshal(s)
	if err != nil {
		return r
	}
	r.Spec = string(raw)
	return r
}

// InPlace: the same generation of one Task whose only difference is its set
// of extra network attachments. Attachments kept on both sides must be
// identical (same Bridge pin, addresses and routes); the primary network and
// everything else are part of the identity and so equal. Tasks with Volumes
// keep their per-operation activation and are replaced instead.
func (d *DockerDriver) InPlace(applied, target reconcile.Resource) bool {
	return inPlaceAttachments(applied, target) || inPlaceSettings(applied, target)
}

// inPlaceSettings: the same generation of one Task whose only difference is
// its in-place settings (ContainerSpec.Created): the same container is
// updated (syncResources); stop values and readiness are sfcd's own.
func inPlaceSettings(applied, target reconcile.Resource) bool {
	if !applied.Present || !target.Present || applied.Generation != target.Generation || applied.Spec == target.Spec {
		return false
	}
	a, errA := DecodeContainer(applied.Spec)
	b, errB := DecodeContainer(target.Spec)
	if errA != nil || errB != nil || b.Created == nil && a.Created == nil || !reflect.DeepEqual(a.Attachments, b.Attachments) {
		return false
	}
	return TaskIdentityResource(applied).Spec == TaskIdentityResource(target).Spec
}

// syncResources brings a running container's resource limits to s with the
// engine's update. Memory below what the container uses fails; the Task
// then waits with that error instead of being replaced.
//
// Only an in-place settings Apply (previous) updates: a change and a return
// to the created values alike (the latter has no Created left). Otherwise
// matchContainer decides.
func (d *DockerDriver) syncResources(ctx context.Context, s ContainerSpec, id engine.Identity, target reconcile.Resource, got container.InspectResponse) (container.InspectResponse, error) {
	if got.HostConfig == nil || got.HostConfig.Memory == s.Memory && got.HostConfig.NanoCPUs == s.NanoCPU {
		return got, nil
	}
	if d.previous == nil || !inPlaceSettings(*d.previous, target) {
		return got, nil
	}
	r := container.Resources{Memory: s.Memory, NanoCPUs: s.NanoCPU, MemorySwap: -1}
	if s.Memory > 0 {
		// The engine's default for a container created with a limit. Never
		// lowered here under the workload memory budget either: the new
		// allowance takes effect when the container is replaced.
		r.MemorySwap = 2 * s.Memory
	}
	if _, err := d.Engine.API.ContainerUpdate(ctx, got.ID, client.ContainerUpdateOptions{Resources: &r}); err != nil {
		return got, fmt.Errorf("update %s resources in place: %w", id.Name, err)
	}
	updated, err := d.Engine.ContainerInspect(ctx, id.Name)
	if err != nil {
		return got, err
	}
	return updated.Container, nil
}

// syncRunning brings a running container's healthcheck and log rotation
// limits to s with the engine's running update (sfed purpose 41), like
// syncResources only for an in-place settings Apply. An engine without that
// update, or one that refuses it, leaves the container as it is and the Task
// waits with that reason; it is not replaced behind the user's back.
func (d *DockerDriver) syncRunning(ctx context.Context, s ContainerSpec, id engine.Identity, target reconcile.Resource, got container.InspectResponse) (container.InspectResponse, error) {
	if got.Config == nil || got.HostConfig == nil || d.previous == nil || !inPlaceSettings(*d.previous, target) {
		return got, nil
	}
	var u engine.RunningUpdate
	if s.Process != nil && s.Process.Healthcheck != nil && !reflect.DeepEqual(got.Config.Healthcheck, s.Process.Healthcheck) {
		u.Healthcheck = cloneHealth(s.Process.Healthcheck)
	}
	if s.Logging != nil && !s.Logging.Matches(got.HostConfig.LogConfig) {
		if got.HostConfig.LogConfig.Type != s.Logging.Driver {
			return got, fmt.Errorf("update %s logging in place: driver %q cannot change on a running container", id.Name, s.Logging.Driver)
		}
		u.LogOpts = map[string]string{}
		for key, value := range s.Logging.Options {
			if got.HostConfig.LogConfig.Config[key] == value {
				continue
			}
			if !slices.Contains(engine.RunningLogKeys, key) {
				return got, fmt.Errorf("update %s logging in place: option %q cannot change on a running container", id.Name, key)
			}
			u.LogOpts[key] = value
		}
	}
	if u.Healthcheck == nil && len(u.LogOpts) == 0 {
		return got, nil
	}
	if len(u.LogOpts) == 0 {
		u.LogOpts = nil
	}
	update := d.UpdateRunning
	if update == nil {
		update = d.Engine.UpdateRunning
	}
	if _, err := update(ctx, got.ID, u); err != nil {
		return got, fmt.Errorf("update %s healthcheck or log rotation in place: %w", id.Name, err)
	}
	updated, err := d.Engine.ContainerInspect(ctx, id.Name)
	if err != nil {
		return got, err
	}
	return updated.Container, nil
}

// withSettingsOf is got as removal compares it with s. A change of in-place
// settings that the engine refused, or applied in part, leaves the container
// with some of its earlier ones; they do not say whose container it is.
func withSettingsOf(got container.InspectResponse, s ContainerSpec) container.InspectResponse {
	if got.Config == nil || got.HostConfig == nil {
		return got
	}
	config, host := *got.Config, *got.HostConfig
	host.Memory, host.NanoCPUs = s.Memory, s.NanoCPU
	if s.Logging != nil && host.LogConfig.Type == s.Logging.Driver {
		host.LogConfig = s.Logging.Native()
	}
	if s.Process != nil {
		config.Healthcheck = s.Process.Healthcheck
	}
	got.Config, got.HostConfig = &config, &host
	return got
}

func inPlaceAttachments(applied, target reconcile.Resource) bool {
	if !applied.Present || !target.Present || applied.Generation != target.Generation || applied.Spec == target.Spec {
		return false
	}
	a, errA := DecodeContainer(applied.Spec)
	b, errB := DecodeContainer(target.Spec)
	if errA != nil || errB != nil || len(a.Volumes)+len(a.RemoteVolumes)+len(b.Volumes)+len(b.RemoteVolumes) != 0 {
		return false
	}
	if TaskIdentityResource(applied).Spec != TaskIdentityResource(target).Spec {
		return false
	}
	before := map[string]TaskAttachment{}
	for _, x := range a.Attachments {
		before[x.Bridge] = x
	}
	for _, y := range b.Attachments {
		if x, kept := before[y.Bridge]; kept && !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}

// syncAttachments brings an existing same-generation container to the target
// attachment set: it pins and connects attachments the target adds, then
// disconnects and returns the pins of attachments it drops. A repeat after a
// lost reply finds the work done: connect is skipped for a present endpoint,
// and a dropped pin is returned only after its endpoint is gone.
func (d *DockerDriver) syncAttachments(ctx context.Context, s ContainerSpec, id engine.Identity, target reconcile.Resource, got container.InspectResponse) (container.InspectResponse, error) {
	if d.previous == nil || !inPlaceAttachments(*d.previous, target) {
		return got, nil
	}
	old, err := DecodeContainer(d.previous.Spec)
	if err != nil {
		return got, err
	}
	if got.NetworkSettings == nil {
		return got, engine.ErrOwnership
	}
	leases, err := d.acquireNetworks(ctx, s, id)
	if err != nil {
		return got, err
	}
	changed := false
	for i, a := range s.Networks() {
		if i == 0 || taskEndpoint(got.NetworkSettings, leases[i]) != nil {
			continue
		}
		for _, address := range []netip.Addr{a.IPv4, a.IPv6} {
			if address.IsValid() && !allowedTaskAddress(address, leases[i].Spec) {
				return got, network.ErrPolicy
			}
		}
		ipam := &dockernet.EndpointIPAMConfig{IPv4Address: a.IPv4, IPv6Address: a.IPv6}
		if err = ctx.Err(); err != nil {
			return got, err
		}
		if err = d.Engine.NetworkConnect(ctx, leases[i].NetworkID, client.NetworkConnectOptions{Container: got.ID, EndpointConfig: &dockernet.EndpointSettings{IPAMConfig: ipam}}); err != nil {
			return got, err
		}
		changed = true
	}
	kept := map[string]bool{}
	for _, a := range s.Networks() {
		kept[a.Bridge] = true
	}
	consumer := containerConsumer(id)
	var errs []error
	for _, a := range old.Attachments {
		if kept[a.Bridge] {
			continue
		}
		bridges := d.bridgeManager(old, a.BridgeOwner)
		if bridges == nil {
			errs = append(errs, engine.ErrOwnership)
			continue
		}
		lease, inspectErr := bridges.InspectConsumer(ctx, a.Bridge, consumer, a.BridgeGeneration)
		if errors.Is(inspectErr, reconcile.ErrLease) {
			// No pin: an earlier attempt disconnected and then returned it.
			continue
		}
		if inspectErr != nil {
			errs = append(errs, inspectErr)
			continue
		}
		if taskEndpoint(got.NetworkSettings, lease) != nil {
			if err = d.Engine.NetworkDisconnect(ctx, lease.NetworkID, client.NetworkDisconnectOptions{Container: got.ID}); err != nil {
				errs = append(errs, err)
				continue
			}
			changed = true
		}
		if err = bridges.ReturnConsumer(a.Bridge, consumer, a.BridgeGeneration); err != nil {
			errs = append(errs, err)
		}
	}
	if err = errors.Join(errs...); err != nil {
		return got, err
	}
	if !changed {
		return got, nil
	}
	fresh, err := d.Engine.ContainerInspect(ctx, got.ID)
	return fresh.Container, err
}

// AttachmentClosed reports whether an extra attachment that an in-place Apply
// detached is fully closed on this node: the settled Applied target of that
// generation no longer carries its Bridge, and its pin is returned. The pin
// is returned only after the engine endpoint is gone (syncAttachments), so
// this is the owner's witness for releasing the attachment's fixed addresses.
func (m *Manager) AttachmentClosed(ctx context.Context, key string, generation uint64, detached TaskAttachment) (bool, error) {
	r, err := m.journal.Read(key)
	if err != nil {
		return false, err
	}
	if generation == 0 || detached.Bridge == "" || detached.BridgeGeneration == 0 || r.State.Pending != nil || !r.State.Applied.Present || r.State.Applied.Generation != generation || r.State.Applied != r.State.Desired.Resource {
		return false, nil
	}
	s, err := DecodeContainer(r.State.Applied.Spec)
	if err != nil {
		return false, err
	}
	for _, a := range s.Networks() {
		if a.Bridge == detached.Bridge {
			return false, nil
		}
	}
	bridges := m.driver.bridgeManager(s, detached.BridgeOwner)
	if bridges == nil {
		return false, engine.ErrOwnership
	}
	// Any pin of this consumer, at any Bridge generation, keeps it open:
	// InspectConsumer's ErrLease also means a pin at another generation.
	journal, ok := bridges.(interface {
		View(string) (reconcile.Record, error)
	})
	if !ok {
		return false, engine.ErrOwnership
	}
	id, err := m.driver.Engine.Identity("container", key, TaskIdentityResource(r.State.Applied))
	if err != nil {
		return false, err
	}
	record, err := journal.View(detached.Bridge)
	if err != nil {
		return false, err
	}
	_, held := record.Consumers[containerConsumer(id)]
	return !held, nil
}

// AddressDetached reports whether address, a fixed address of an extra
// attachment that an in-place Apply detached, is off this Task's container
// at generation: the settled Applied target of that generation no longer
// carries it and no engine endpoint of the container holds it, neither as
// its IPAM request nor as its live address. It is the owner's witness for
// releasing that address while the Task itself keeps running (Z1), where
// AttachmentClosed needs the detached Bridge lease the owner may not know.
func (m *Manager) AddressDetached(ctx context.Context, key string, generation uint64, address netip.Addr) (bool, error) {
	if ctx == nil || generation == 0 || !address.IsValid() {
		return false, ErrPlacement
	}
	before, err := m.journal.Read(key)
	if err != nil {
		return false, err
	}
	if before.State.Pending != nil || !before.State.Applied.Present || before.State.Applied.Generation != generation || before.State.Applied != before.State.Desired.Resource {
		return false, nil
	}
	s, err := DecodeContainer(before.State.Applied.Spec)
	if err != nil {
		return false, err
	}
	for _, a := range s.Networks() {
		if a.IPv4 == address || a.IPv6 == address {
			return false, nil
		}
	}
	native, _, err := m.NetworkIdentity(ctx, key, generation)
	if err != nil {
		return false, err
	}
	got, err := m.driver.Engine.ContainerInspect(ctx, native)
	if err != nil {
		return false, err
	}
	if got.Container.NetworkSettings != nil {
		for _, e := range got.Container.NetworkSettings.Networks {
			if e == nil {
				continue
			}
			if e.IPAddress == address || e.GlobalIPv6Address == address || e.IPAMConfig != nil && (e.IPAMConfig.IPv4Address == address || e.IPAMConfig.IPv6Address == address) {
				return false, nil
			}
		}
	}
	after, err := m.journal.Read(key)
	if err != nil || !sameProbeTask(before, after) || ctx.Err() != nil {
		return false, errors.Join(reconcile.ErrPending, err, ctx.Err())
	}
	return true, nil
}

// unfinishedNetworks is the Applied spec of an Apply that changes the extra
// networks of the running container and has not finished.
func (d *DockerDriver) unfinishedNetworks(op reconcile.Operation) (ContainerSpec, bool) {
	if op.Kind != reconcile.Apply || !inPlaceAttachments(d.applied, op.Target) {
		return ContainerSpec{}, false
	}
	old, err := DecodeContainer(d.applied.Spec)
	return old, err == nil
}

// attachmentsNotIn is the extra networks of s that other does not have.
func attachmentsNotIn(s, other ContainerSpec) []TaskAttachment {
	var out []TaskAttachment
	for _, a := range s.Attachments {
		if !slices.ContainsFunc(other.Attachments, func(b TaskAttachment) bool { return b.Bridge == a.Bridge }) {
			out = append(out, a)
		}
	}
	return out
}

// changedNetworks is s with every network whose pin an unfinished change of the
// extra networks may hold, and the leases of those the change adds or drops
// that are pinned, by Bridge. This node may have no record at all of such a
// network: it then holds no pin, and the removal leaves it out. Without an
// unfinished change it is s itself.
func (d *DockerDriver) changedNetworks(ctx context.Context, s ContainerSpec, id engine.Identity, op reconcile.Operation) (all ContainerSpec, optional []TaskAttachment, pinned map[string]network.BridgeLease, err error) {
	old, changing := d.unfinishedNetworks(op)
	if !changing {
		return s, nil, nil, nil
	}
	optional = slices.Concat(attachmentsNotIn(s, old), attachmentsNotIn(old, s))
	all, pinned = s, map[string]network.BridgeLease{}
	all.Attachments = nil
	for _, a := range slices.Concat(s.Attachments, attachmentsNotIn(old, s)) {
		if slices.ContainsFunc(optional, func(b TaskAttachment) bool { return b.Bridge == a.Bridge }) {
			bridges := d.bridgeManager(s, a.BridgeOwner)
			if bridges == nil {
				return s, nil, nil, engine.ErrOwnership
			}
			lease, inspectErr := bridges.InspectConsumer(ctx, a.Bridge, containerConsumer(id), a.BridgeGeneration)
			switch {
			case errors.Is(inspectErr, storage.ErrMissing):
				continue
			case errors.Is(inspectErr, reconcile.ErrLease):
				// Never taken or already returned.
			case inspectErr != nil:
				return s, nil, nil, inspectErr
			default:
				pinned[a.Bridge] = lease
			}
		}
		all.Attachments = append(all.Attachments, a)
	}
	return all, optional, pinned, nil
}

// retiringNetworks reads the pins of the container got for its removal. A
// change of its extra networks that did not finish leaves it on any of those
// the change adds or drops. all is s with every such network, whose pins the
// removal returns; matched is s with those the container is on, and leases
// follows matched.Networks().
func (d *DockerDriver) retiringNetworks(ctx context.Context, s ContainerSpec, id engine.Identity, op reconcile.Operation, got container.InspectResponse) (all, matched ContainerSpec, leases []network.BridgeLease, err error) {
	all, optional, pinned, err := d.changedNetworks(ctx, s, id, op)
	if err != nil {
		return s, s, nil, err
	}
	matched = all
	matched.Attachments = nil
	for _, a := range all.Attachments {
		if slices.ContainsFunc(optional, func(b TaskAttachment) bool { return b.Bridge == a.Bridge }) {
			// Without a pin an endpoint on it fails the match.
			if lease, ok := pinned[a.Bridge]; !ok || taskEndpoint(got.NetworkSettings, lease) == nil {
				continue
			}
		}
		matched.Attachments = append(matched.Attachments, a)
	}
	leases, err = d.inspectNetworks(ctx, matched, id)
	return all, matched, leases, err
}
