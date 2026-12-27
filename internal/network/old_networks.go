// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"

	cerrdefs "github.com/containerd/errdefs"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/vishvananda/netlink"
)

// OldSource is what a Bridge takes over: the old cluster's key of it and the
// owner labels the old cluster's engine resources of this node carry.
type OldSource struct {
	Key    string
	Owners []string
}

// oldNetwork is this node's record of one network it took over. The network
// keeps the name and labels the old cluster gave it, so a rollback finds it.
// Shape is what the Bridge wanted of it when it was taken over, and Devices
// the computed device names that stand for its device.
type oldNetwork struct {
	Name, ID, Key, Owner string
	Shape                [32]byte
	Devices              []string
}

// bridgeShape is what a Bridge asks of its network, apart from who runs it.
func bridgeShape(s BridgeSpec) [32]byte {
	s.Owner, s.Lifecycle = "", schema.Lifecycle{}
	s.Pools = slices.Clone(s.Pools)
	for i := range s.Pools {
		s.Pools[i].Owner = ""
	}
	raw, _ := json.Marshal(s)
	return sha256.Sum256(raw)
}

// oldStore is the records file. Every owner this sfcd runs shares one, so a
// key rotation neither loses a record nor overwrites another owner's.
type oldStore struct {
	path    string
	mu      sync.Mutex
	records map[string]oldNetwork // by Bridge key
}

var (
	oldStores sync.Map // path -> *oldStore
	// localDevices maps a computed device name to the taken-over device.
	localDevices sync.Map
)

// LocalDevice is the device this node runs the Bridge of the computed name on:
// the name itself, unless its network was taken over from the old cluster.
func LocalDevice(name string) string {
	if old, ok := localDevices.Load(name); ok {
		return old.(string)
	}
	return name
}

func (r oldNetwork) identity() engine.Identity {
	return engine.Identity{Name: r.Name, Labels: map[string]string{"org.sfc.owner": r.Owner, "org.sfc.kind": "bridge", "org.sfc.key": r.Key}}
}

func (r oldNetwork) register() {
	for _, device := range r.Devices {
		localDevices.Store(device, bridgeDeviceName(r.identity()))
	}
}

// OldNetworks are the old cluster's Engine networks this node's Bridges run
// on. A record is on disk before its network is used.
type OldNetworks struct {
	store  *oldStore
	source func(context.Context, string) (OldSource, bool, error)
	open   func() bool // the cutover is not closed
	// mtu reads a device's MTU, which the Engine does not report.
	mtu func(string) (int, bool)
}

// OpenOldNetworks reads the records at path.
func OpenOldNetworks(path string, source func(context.Context, string) (OldSource, bool, error), open func() bool) (*OldNetworks, error) {
	store, ok := oldStores.Load(path)
	if !ok {
		records := map[string]oldNetwork{}
		raw, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(raw, &records)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read the taken-over networks %s: %w", path, err)
		}
		store, _ = oldStores.LoadOrStore(path, &oldStore{path: path, records: records})
	}
	o := &OldNetworks{store: store.(*oldStore), source: source, open: open, mtu: deviceMTU}
	for _, r := range o.all() {
		r.register()
	}
	return o, nil
}

func deviceMTU(name string) (int, bool) {
	link, err := netlink.LinkByName(name)
	if err != nil {
		return 0, false
	}
	return link.Attrs().MTU, true
}

func (o *OldNetworks) all() map[string]oldNetwork {
	if o == nil {
		return nil
	}
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	return maps.Clone(o.store.records)
}

// Keys are the old cluster's keys of the taken-over networks.
func (o *OldNetworks) Keys() []string {
	var out []string
	for _, r := range o.all() {
		out = append(out, r.Key)
	}
	slices.Sort(out)
	return out
}

func (o *OldNetworks) record(key string) (oldNetwork, bool) {
	r, ok := o.all()[key]
	return r, ok
}

func (o *OldNetworks) identity(key string) (engine.Identity, bool) {
	r, ok := o.record(key)
	if !ok {
		return engine.Identity{}, false
	}
	return r.identity(), true
}

// held reports a taken-over network that must stay.
func (o *OldNetworks) held(key string) bool {
	_, ok := o.record(key)
	return ok && o.open()
}

// save writes the records, key's replaced by r (nil: removed), and keeps the
// change only once it is on disk.
func (o *OldNetworks) save(key string, r *oldNetwork) error {
	s := o.store
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.records)
	old, had := next[key]
	if r == nil {
		delete(next, key)
	} else {
		next[key] = *r
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp, s.path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	if err = errors.Join(dir.Sync(), dir.Close()); err != nil {
		return err
	}
	s.records = next
	if had {
		for _, device := range old.Devices {
			localDevices.Delete(device)
		}
	}
	if r != nil {
		r.register()
	}
	return nil
}

func (o *OldNetworks) forget(key string) error {
	if _, ok := o.record(key); !ok {
		return nil
	}
	return o.save(key, nil)
}

// takeOver makes sure the Bridge's record names the old cluster's network
// before the driver works on the Bridge. A recorded network is checked to be
// there still; without a record the one network of the old key and owners is
// recorded. It returns why the Bridge must not be touched: two candidates, one
// that differs from the Bridge, a network that could be the old one while
// the cutover is open, or a recorded network that is gone while it is open.
func (d *BridgeDriver) takeOver(ctx context.Context, key string, op reconcile.Operation) error {
	o := d.Old
	if o == nil || d.Engine == nil || !op.Target.Present {
		return nil
	}
	s, err := DecodeBridge(op.Target.Spec)
	if err != nil || s.Owner != d.Engine.Owner {
		return nil // the driver reports it.
	}
	own, err := d.Engine.Identity("bridge", key, op.Target)
	if err != nil {
		return nil
	}
	if r, ok := o.record(key); ok {
		got, err := d.Engine.NetworkInspect(ctx, r.Name)
		switch {
		case cerrdefs.IsNotFound(err) && o.open():
			return fmt.Errorf("the old cluster's network %s (id %s) this bridge runs on is gone; no other is made while the cutover is open", r.Name, r.ID)
		case cerrdefs.IsNotFound(err):
			return o.forget(key)
		case err != nil:
			return err
		}
		device := bridgeDeviceName(own)
		if got.Network.ID == r.ID && slices.Contains(r.Devices, device) {
			return nil
		}
		if got.Network.ID != r.ID {
			if why := bridgeDifference(got.Network, s, r.identity()); why != "" {
				return fmt.Errorf("the old cluster's network %s was made again and %s", r.Name, why)
			}
			r.ID = got.Network.ID
		}
		if !slices.Contains(r.Devices, device) {
			r.Devices = append(slices.Clone(r.Devices), device)
		}
		return o.save(key, &r)
	}
	if _, err = d.Engine.NetworkInspect(ctx, own.Name); err == nil {
		return nil // the bridge has its own network already.
	} else if !cerrdefs.IsNotFound(err) {
		return err
	}
	src, ok, err := o.source(ctx, key)
	if err != nil || !ok {
		return err
	}
	listed, err := d.Engine.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("label", "org.sfc.kind=bridge")})
	if err != nil {
		return err
	}
	var found, suspect []string
	for _, n := range listed.Items {
		owner := n.Labels["org.sfc.owner"]
		if n.Labels["org.sfc.kind"] != "bridge" || owner == d.Engine.Owner {
			continue
		}
		switch {
		case n.Labels["org.sfc.key"] != src.Key:
			if o.open() && poolsOverlap(n.IPAM, s) {
				suspect = append(suspect, fmt.Sprintf("%s (its addresses, under key %s, owner %s)", n.Name, n.Labels["org.sfc.key"], owner))
			}
		case slices.Contains(src.Owners, owner):
			found = append(found, n.Name)
		case o.open():
			suspect = append(suspect, fmt.Sprintf("%s (its key, made by unknown owner %s)", n.Name, owner))
		}
	}
	slices.Sort(found)
	slices.Sort(suspect)
	switch {
	case len(found) > 1:
		return fmt.Errorf("the old cluster has %d networks for %s (%s); none is taken over and no other is made", len(found), src.Key, strings.Join(found, ", "))
	case len(found) == 0 && len(suspect) != 0:
		err = fmt.Errorf("no network is taken over for %s and none is made while the cutover is open: %s", src.Key, strings.Join(suspect, ", "))
		logsub.Changed(logsub.Network, "cutover/bridge/"+key, "cutover: bridge %s: %v", key, err)
		return err
	case len(found) == 0:
		return nil
	}
	got, err := d.Engine.NetworkInspect(ctx, found[0])
	if err != nil {
		return err
	}
	r := oldNetwork{Name: got.Network.Name, ID: got.Network.ID, Key: src.Key, Owner: got.Network.Labels["org.sfc.owner"], Shape: bridgeShape(s), Devices: []string{bridgeDeviceName(own)}}
	why := bridgeDifference(got.Network, s, r.identity())
	if mtu, ok := o.mtu(bridgeDeviceName(r.identity())); why == "" && ok && mtu != s.MTU {
		why = fmt.Sprintf("has MTU %d where the bridge wants %d", mtu, s.MTU)
	}
	if why != "" {
		return fmt.Errorf("the old cluster's network %s is not taken over and no other is made: it %s", r.Name, why)
	}
	if err = o.save(key, &r); err != nil {
		return err
	}
	logsub.ClearChanged(logsub.Network, "cutover/bridge/"+key)
	logsub.Infof(logsub.Network, "cutover: bridge %s runs on the old cluster's network %s (id %s)", key, r.Name, r.ID)
	return nil
}

func poolsOverlap(ipam dockernet.IPAM, s BridgeSpec) bool {
	for _, c := range ipam.Config {
		for _, p := range s.Pools {
			if c.Subnet.IsValid() && c.Subnet.Overlaps(p.Prefix) {
				return true
			}
		}
	}
	return false
}

// replaceOld removes a taken-over network whose Bridge now asks for something
// else, so that the create that follows makes the Bridge's own. Not while the
// cutover is open, and not with containers on it.
func (d *BridgeDriver) replaceOld(ctx context.Context, key string, s BridgeSpec) (bool, error) {
	r, ok := d.Old.record(key)
	if !ok || r.Shape == bridgeShape(s) {
		return false, nil
	}
	if d.Old.open() {
		return false, fmt.Errorf("the bridge changed and runs on the old cluster's network %s, which is not replaced while the cutover is open (sfcd cutover close)", r.Name)
	}
	got, err := d.Engine.NetworkInspect(ctx, r.Name)
	if err == nil {
		if len(got.Network.Containers) != 0 {
			return false, fmt.Errorf("the bridge changed and the old cluster's network %s still has containers; it is replaced once they are gone", r.Name)
		}
		if d.Hooks != nil {
			done := d.Hooks.ExpectRemove(got.Network.ID)
			defer done()
		}
		err = d.Engine.NetworkRemove(ctx, got.Network.ID)
	}
	if err != nil && !cerrdefs.IsNotFound(err) {
		return false, err
	}
	logsub.Infof(logsub.Network, "cutover: bridge %s changed: the old cluster's network %s is removed and the bridge's own is made", key, r.Name)
	return true, d.Old.forget(key)
}

// checkOld keeps a taken-over network from counting as applied while the
// Bridge asks for something else, or while a managed gateway has no
// protection: its create never ran here.
func (d *BridgeDriver) checkOld(ctx context.Context, key string, s BridgeSpec, op reconcile.Operation) error {
	r, ok := d.Old.record(key)
	if !ok {
		return nil
	}
	if r.Shape != bridgeShape(s) {
		return fmt.Errorf("the bridge changed: the old cluster's network %s has to be removed and made again", r.Name)
	}
	if s.GatewayMode != ManagedGatewayMode {
		return nil
	}
	if d.Protect == nil {
		return errors.New("managed gateway requires original native protection")
	}
	return d.Protect(ctx, key, op.Target)
}

// bridgeDifference names the first thing that keeps matchBridge from
// accepting n, "" when it accepts it.
func bridgeDifference(n dockernet.Inspect, s BridgeSpec, id engine.Identity) string {
	if matchBridge(n, s, id) {
		return ""
	}
	options := bridgeOptions(s, id)
	switch {
	case !id.Matches(n.Name, n.Labels):
		return "has other labels"
	case n.Driver != EngineDriver || n.Scope != "local":
		return fmt.Sprintf("uses driver %q scope %q", n.Driver, n.Scope)
	case n.Internal != s.Internal:
		return fmt.Sprintf("has internal=%t where the bridge wants %t", n.Internal, s.Internal)
	case n.EnableIPv4 != *options.EnableIPv4 || n.EnableIPv6 != *options.EnableIPv6:
		return fmt.Sprintf("has ipv4=%t ipv6=%t where the bridge wants ipv4=%t ipv6=%t", n.EnableIPv4, n.EnableIPv6, *options.EnableIPv4, *options.EnableIPv6)
	}
	var have, want []string
	for _, c := range n.IPAM.Config {
		have = append(have, fmt.Sprintf("%s gateway %s range %s", c.Subnet, c.Gateway, c.IPRange))
	}
	for _, c := range options.IPAM.Config {
		want = append(want, fmt.Sprintf("%s gateway %s range %s", c.Subnet, c.Gateway, c.IPRange))
	}
	return fmt.Sprintf("has addresses [%s] and options %v where the bridge wants [%s] and %v", strings.Join(have, "; "), n.Options, strings.Join(want, "; "), options.Options)
}
