// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
)

// BuildPoolRange holds every build network. It is a reserved range, so no
// egress list can open it as a destination.
var BuildPoolRange = netip.MustParsePrefix("198.18.0.0/16")

const buildPoolBits = 29

// TakenPrefix is a prefix a build network must stay clear of, with what
// holds it for the refusal.
type TakenPrefix struct {
	Prefix netip.Prefix
	Holder string
}

// PickBuildPool is the first /29 of BuildPoolRange, from where seed points,
// that overlaps nothing taken. With none free the error names a prefix in
// the way and its holder.
func PickBuildPool(seed [32]byte, taken []TakenPrefix) (netip.Prefix, error) {
	const count = 1 << (buildPoolBits - 16)
	base := BuildPoolRange.Addr().As4()
	start := binary.BigEndian.Uint32(seed[:4]) % count
	var blocker TakenPrefix
	for i := range uint32(count) {
		var a [4]byte
		binary.BigEndian.PutUint32(a[:], binary.BigEndian.Uint32(base[:])+((start+i)%count)<<(32-buildPoolBits))
		p := netip.PrefixFrom(netip.AddrFrom4(a), buildPoolBits)
		free := true
		for _, t := range taken {
			if t.Prefix.Overlaps(p) {
				free, blocker = false, t
				break
			}
		}
		if free {
			return p, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%w: no /%d of %s is free for a build network: %s is held by %s", ErrPolicy, buildPoolBits, BuildPoolRange, blocker.Prefix, blocker.Holder)
}

// BuildBridge is the network one build's container joins: its own /29
// behind a managed gateway, shared with nothing. job is the build's digest.
func BuildBridge(owner string, job [32]byte, prefix netip.Prefix, mtu int) (BridgeSpec, error) {
	if prefix.Bits() != buildPoolBits || !BuildPoolRange.Contains(prefix.Addr()) || prefix != prefix.Masked() {
		return BridgeSpec{}, ErrPolicy
	}
	name := "build-" + hex.EncodeToString(job[:8])
	gateway := prefix.Addr().Next()
	s := BridgeSpec{Schema: 1, Network: name, Owner: owner, MTU: mtu, GatewayMode: ManagedGatewayMode, Lifecycle: schema.Lifecycle{},
		Pools: []Pool{{ID: name, Network: name, Owner: owner, MTU: mtu, Prefix: prefix, Gateway: gateway}}}
	raw, err := json.Marshal(s)
	if err != nil {
		return BridgeSpec{}, err
	}
	return DecodeBridge(string(raw))
}

// BuildBridgeKey is the engine identity key of a build's network.
func BuildBridgeKey(job [32]byte) string { return "build/" + hex.EncodeToString(job[:]) }

// BuildNetwork makes or removes the network of one build. It is no cluster
// resource: it has no Bridge journal entry, and the caller keeps the record
// that says it exists. protect has to have the network's isolation in place
// before a create is sent.
func (m *Manager) BuildNetwork(ctx context.Context, job [32]byte, s BridgeSpec, kind reconcile.Kind, protect BridgeProtection) (string, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	key := BuildBridgeKey(job)
	op := reconcile.Operation{Kind: kind, Target: reconcile.Resource{Generation: 1, Present: true, Spec: string(raw)}}
	driver := &BridgeDriver{Engine: m.driver.Engine, Hooks: m.driver.Hooks, Protect: protect}
	_, id, err := driver.parameters(key, op)
	if err != nil {
		return "", err
	}
	outcome, err := driver.Execute(ctx, key, op)
	if err == nil && outcome != reconcile.EffectApplied {
		err = errors.New("the engine did not confirm the build network")
	}
	return id.Name, err
}
