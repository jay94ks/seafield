// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The ingress backend grant, gateway side (placement-ingress design 3). A
// node placed for an app's slot, but neither a member of its network nor the
// owner of its ingress goal, serves it from a node-local instance whose
// backends are granted: the owners report them without an address, and each
// connection is a stream the owner opens after its own check (ingress_grant.go).
// Nothing here is stored in Raft: the instance follows the committed
// Placement and goal and the live reports, and drains with them.

// grantInstancePrefix starts the key of a grant instance; the goal's ingress
// key, its generation and a count follow (nextGrantInstanceKey), so a retired
// (Gone) instance never blocks a later one for the same goal.
const grantInstancePrefix = ingress.LocalInstancePrefix

// gateways are the keys of the nodes placed for the app, as of this table.
func (t *grantTable) gateways(tenant, app string) [][32]byte {
	if t == nil {
		return nil
	}
	var out [][32]byte
	prefix := tenant + "\x00" + app + "\x00"
	seen := map[[32]byte]bool{}
	for entry, nodes := range t.placed {
		if !strings.HasPrefix(entry, prefix) {
			continue
		}
		for _, key := range nodes {
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	slices.SortFunc(out, func(a, b [32]byte) int { return strings.Compare(string(a[:]), string(b[:])) })
	return out
}

// grantedBackend is o's backend as a placed gateway sees it: no address, the
// owner and what its request names.
func grantedBackend(o ownedBackend, owner [32]byte) ingress.BackendSpec {
	b := o.Backend
	b.Address = netip.Addr{}
	b.Grant = &ingress.BackendGrant{Owner: hex.EncodeToString(owner[:]), Key: o.Key, Service: o.Service}
	return b
}

// grantInstanceKey is the key of the live grant instance of goal key, or ""
// when none is kept that has not been retired.
func (r *Runtime) grantInstanceKey(key string) string {
	prefix := grantInstancePrefix + key + "#"
	for _, k := range r.ingress.Keys() {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if o, err := r.ingress.Observe(k); err == nil && !o.Gone {
			return k
		}
	}
	return ""
}

// grantGoals are the ingress goals this node serves through a grant: dynamic
// goals of an app whose slot Placement names this node, owned by another
// node. A goal this node owns keeps the normal path and gets no grant
// instance.
func grantGoals(apps map[string]map[string]bool, p control.ResourceProjection, node string, self [32]byte) map[string]bool {
	out := map[string]bool{}
	for key, g := range p.Goals {
		if g.Ingress == nil || !g.Ingress.DynamicBackends || g.Goal.Owner == self || !apps[g.Ingress.Tenant+"\x00"+g.Ingress.App][node] {
			continue
		}
		out[key] = true
	}
	return out
}

// nextGrantInstanceKey names the next grant instance of key: the goal's
// generation and how many instances of this goal this node has kept before
// (retired ones stay in the journal), so the name is the same on every
// restart and never reuses a Gone instance's key.
func (r *Runtime) nextGrantInstanceKey(key string, generation uint64) string {
	// A retired instance keeps a floor (Manager.RetiredKeys): its key must
	// not be handed out again while that floor stands.
	return grantKeyAfter(append(r.ingress.Keys(), r.ingress.RetiredKeys()...), key, generation)
}

func grantKeyAfter(kept []string, key string, generation uint64) string {
	prefix := grantInstancePrefix + key + "#"
	n := 0
	for _, k := range kept {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	return fmt.Sprintf("%s%d.%d", prefix, generation, n)
}

// grantDrainNonce is the lifecycle nonce of a locally drained instance: it
// only has to be non-zero and stable.
func grantDrainNonce(key string) [16]byte {
	sum := sha256.Sum256([]byte("grant-drain\x00" + key))
	return [16]byte(sum[:16])
}

// reconcileGrantInstances makes this node's grant instances match the
// committed Placement and goals: one per dynamic ingress goal of an app this
// node is placed for and does not own, drained (in-flight requests finish,
// then Gone) when the placement, the goal or the feature goes.
func (r *Runtime) reconcileGrantInstances(v cluster.View, p control.ResourceProjection) error {
	if r.ingress == nil {
		return nil
	}
	table := r.grants.table.Load()
	active := table != nil && r.liveBackendsActive() && r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressBackendGrantV1)
	node := r.Engine().ObservedNodeID()
	self := r.Identity.Public
	want := map[string]bool{}
	var failures error
	if active {
		r.grants.mu.Lock()
		apps := r.grants.apps
		r.grants.mu.Unlock()
		for key := range grantGoals(apps.byApp(), p, node, self) {
			want[key] = true
			spec := *p.Goals[key].Ingress
			o := v.State.Object(key)
			if o.Revision == 0 || o.Generation == 0 {
				continue
			}
			instance := r.grantInstanceKey(key)
			if instance == "" {
				instance = r.nextGrantInstanceKey(key, o.Generation)
			}
			if !spec.Lifecycle.Drain {
				spec = r.liveSpecAs(key, instance, p, spec)
			}
			if err := r.ingress.Reconcile(r.ctx, instance, o.Revision, o.Generation, &spec); err != nil && !errors.Is(err, ingress.ErrBackendsPending) {
				failures = errors.Join(failures, fmt.Errorf("ingress grant %s: %w", key, err))
			}
		}
	}
	for _, k := range r.ingress.Keys() {
		if !strings.HasPrefix(k, grantInstancePrefix) {
			continue
		}
		goal, _, _ := strings.Cut(strings.TrimPrefix(k, grantInstancePrefix), "#")
		if want[goal] {
			continue
		}
		observed, err := r.ingress.Observe(k)
		if err != nil || observed.Gone {
			continue
		}
		kept, ok := r.ingress.Kept(k)
		if !ok {
			continue
		}
		if !kept.Lifecycle.Drain {
			kept.Lifecycle = schema.Lifecycle{Drain: true, Nonce: grantDrainNonce(k)}
		}
		if err = r.ingress.Reconcile(r.ctx, k, observed.Revision, observed.Generation, &kept); err != nil {
			failures = errors.Join(failures, fmt.Errorf("ingress grant drain %s: %w", k, err))
		}
	}
	return failures
}

// DialGrant opens one connection to a granted backend: a stream to the node
// that runs its task, which checks the placement and dials locally.
func (d ingressDependencies) DialGrant(ctx context.Context, b ingress.BackendSpec) (net.Conn, error) {
	return d.dialGrant(ctx, b, false)
}

// DialGrantPacket is DialGrant for a udp seat: a connection whose Read and
// Write each carry one datagram (the stream is length-framed).
func (d ingressDependencies) DialGrantPacket(ctx context.Context, b ingress.BackendSpec) (net.Conn, error) {
	c, err := d.dialGrant(ctx, b, true)
	if err != nil {
		return nil, err
	}
	return newDatagramConn(c), nil
}

func (d ingressDependencies) dialGrant(ctx context.Context, b ingress.BackendSpec, datagram bool) (net.Conn, error) {
	if b.Grant == nil {
		return nil, &ingress.GrantError{Code: "unreachable", Err: errors.New("not a granted backend")}
	}
	raw, err := hex.DecodeString(b.Grant.Owner)
	if err != nil || len(raw) != 32 {
		return nil, &ingress.GrantError{Code: "unreachable", Err: errors.New("bad owner")}
	}
	peer, ok := d.r.Mesh.Peer(sfcp.Identity(raw))
	if !ok || !peer.Member {
		return nil, &ingress.GrantError{Code: "unreachable", Err: errors.New("owner is not a reachable member")}
	}
	body, _ := json.Marshal(grantRequest{Schema: 1, Key: b.Grant.Key, Service: b.Grant.Service, Task: b.Task, Generation: b.Generation, Datagram: datagram})
	session, err := d.r.Mesh.Dial(ctx, peer)
	if err != nil {
		return nil, &ingress.GrantError{Code: "unreachable", Err: err}
	}
	stream, reply, err := session.OpenIngressConnect(ctx, body)
	if err != nil {
		return nil, &ingress.GrantError{Code: "unreachable", Err: err}
	}
	var answer grantReply
	if json.Unmarshal(reply, &answer) != nil || (answer.Code == "" && stream == nil) {
		if stream != nil {
			_ = stream.Close()
		}
		return nil, &ingress.GrantError{Code: "unreachable", Err: errors.New("bad reply")}
	}
	if answer.Code != "" {
		if stream != nil {
			_ = stream.Close()
		}
		return nil, &ingress.GrantError{Code: answer.Code}
	}
	return &grantConn{Stream: stream, local: grantAddr("local"), remote: grantAddr(b.Grant.Owner[:8])}, nil
}

// grantConn is a granted stream as a net.Conn.
type grantConn struct {
	sfcp.Stream
	local, remote net.Addr
}

type grantAddr string

func (a grantAddr) Network() string { return "sfcp-grant" }
func (a grantAddr) String() string  { return string(a) }

// SetRealtime and SetOrdinary tell the forwarding path what the connection
// carries now.
func (c *grantConn) SetRealtime() {
	if s, ok := c.Stream.(interface{ SetRealtime() }); ok {
		s.SetRealtime()
	}
}

func (c *grantConn) SetOrdinary() {
	if s, ok := c.Stream.(interface{ SetOrdinary() }); ok {
		s.SetOrdinary()
	}
}

func (c *grantConn) LocalAddr() net.Addr  { return c.local }
func (c *grantConn) RemoteAddr() net.Addr { return c.remote }
func (c *grantConn) Read(b []byte) (int, error) {
	n, err := c.Stream.Read(b)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	return n, err
}

func (c *grantConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.Stream.(sfcp.DuplexStream); ok {
		return d.SetReadDeadline(t)
	}
	return c.Stream.SetDeadline(t)
}

func (c *grantConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.Stream.(sfcp.DuplexStream); ok {
		return d.SetWriteDeadline(t)
	}
	return c.Stream.SetDeadline(t)
}
