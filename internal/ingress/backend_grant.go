// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"time"
)

// A granted backend (BackendSpec.Grant) is one this node reaches without
// being a member of the app network (placement-ingress design 3). It has no
// address here and no network dependency to acquire; each connection is a
// stream the task's node opens (GrantDialer). Everything above the dial,
// balance, health, retry, TLS to the backend and metrics, is the same as for
// any backend.

// GrantDialer opens one connection to a granted backend. The app package
// implements it over SFCP IngressConnect; a refusal returns an error whose
// text starts with the reason code (GrantCode).
type GrantDialer interface {
	DialGrant(ctx context.Context, b BackendSpec) (net.Conn, error)
}

// Codes of an owner's answer that are the cluster's decision, not a node going
// away.
const (
	grantDenied = "denied"
	grantOff    = "grant-off"
)

// GrantError is a refusal or failure of one granted dial; Code is the
// owner's reason (denied, grant-off, dial-failed) or "unreachable".
type GrantError struct {
	Code string
	Err  error
}

func (e *GrantError) Error() string {
	if e.Err != nil {
		return "ingress grant " + e.Code + ": " + e.Err.Error()
	}
	return "ingress grant " + e.Code
}
func (e *GrantError) Unwrap() error { return e.Err }

// passing reports a refusal the task's node can stop giving by itself: its
// table or the container is about to be ready again.
func (e *GrantError) passing() bool { return e.Code == "denied" || e.Code == "dial-failed" }

var errNoGrantDialer = errors.New("ingress grant is not available on this node")

// grantSuffix ends the placeholder host a granted backend's URL carries. It
// is never resolved: dialBackend recognizes it first and dials the grant.
const grantSuffix = ".grant.invalid"

// grantHost is the placeholder host of b: unique per backend generation, so
// the health hub and the transports keep separate state for each.
func grantHost(b BackendSpec) string {
	sum := sha256.Sum256([]byte(b.ID + "\x00" + b.Grant.Key + "\x00" + b.Grant.Service + "\x00" + b.Task + "\x00" + b.Grant.Owner))
	return "g" + hex.EncodeToString(sum[:12]) + grantSuffix + "." + itoa(b.Generation)
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// where is the backend's place for logs and snapshots.
func (b BackendSpec) where() string {
	if b.Grant != nil {
		o := b.Grant.Owner
		if len(o) > 8 {
			o = o[:8]
		}
		return "grant:" + o
	}
	return b.Address.String()
}

type backendGrantKey struct{}

// withBackendGrant carries the selected granted backend to the dialer.
func withBackendGrant(ctx context.Context, b BackendSpec) context.Context {
	if b.Grant == nil {
		return ctx
	}
	return context.WithValue(ctx, backendGrantKey{}, b)
}

func isGrantHost(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	return strings.Contains(host, grantSuffix+".")
}

// dialGranted dials the granted backend the request selected. A grant host
// without a selected backend never dials.
func (i *instance) dialGranted(ctx context.Context, s Spec) (net.Conn, error) {
	b, ok := ctx.Value(backendGrantKey{}).(BackendSpec)
	dialer, can := i.manager.deps.(GrantDialer)
	if !ok || !can {
		return nil, &GrantError{Code: "unreachable", Err: errNoGrantDialer}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.DialTimeoutMS)*time.Millisecond)
	defer cancel()
	slowFrom(ctx).step(phaseSFCPOpen)
	conn, err := dialer.DialGrant(ctx, b)
	slowFrom(ctx).step(phaseDial)
	return conn, err
}

// acquireBackend and releaseBackend are the manager's only calls into the
// network dependency: a granted backend has none.
func (m *Manager) acquireBackend(ctx context.Context, b BackendSpec, consumer string) error {
	if b.Grant != nil {
		return nil
	}
	return m.deps.Acquire(ctx, b, consumer)
}

func (m *Manager) releaseBackend(ctx context.Context, b BackendSpec, consumer string) error {
	if b.Grant != nil {
		return nil
	}
	return m.deps.Release(ctx, b, consumer)
}
