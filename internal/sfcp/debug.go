// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"encoding/hex"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/logsub"
)

// Debug lines of SFCP (node.yaml diagnostics.debug: [sfcp]). They keep the
// serverFailure discipline: only local constants, fixed categories,
// authenticated peer keys and names, and validated frame scalars. Never
// err.Error(), endpoints, fields, signatures, tickets or secret values.

func debugOn() bool { return logsub.DebugOn(logsub.SFCP) }

func peerKey(peer Identity) string {
	if peer == (Identity{}) {
		return "unknown"
	}
	return hex.EncodeToString(peer[:8])
}

func cause(err error) string {
	if err == nil {
		return "ok"
	}
	return serverFailureCause(err)
}

// debugServed logs one request this node answered.
func debugServed(network string, peer Identity, f Frame, took time.Duration, err error) {
	if !debugOn() {
		return
	}
	logsub.Debugf(logsub.SFCP, "SFCP served: transport=%s peer=%s purpose=%d kind=%d request=%d took=%s result=%s",
		network, peerKey(peer), f.Purpose, f.Kind, f.Request, took.Round(time.Microsecond), cause(err))
}

// debugCall logs one request this node sent.
func debugCall(peer Identity, f Frame, took time.Duration, err error) {
	if !debugOn() {
		return
	}
	stage := ""
	var ce *CallError
	if errors.As(err, &ce) {
		stage = " stage=" + ce.Stage
	}
	logsub.Debugf(logsub.SFCP, "SFCP call: peer=%s purpose=%d kind=%d took=%s result=%s%s",
		peerKey(peer), f.Purpose, f.Kind, took.Round(time.Microsecond), cause(err), stage)
}

// debugEngine logs one engine-socket request sfcd answered. op is a
// registered handler name, a local constant.
func debugEngine(f Frame, op string, took time.Duration, err error) {
	if !debugOn() {
		return
	}
	logsub.Debugf(logsub.SFCP, "SFCP served: transport=engine purpose=%d op=%s took=%s result=%s",
		f.Purpose, op, took.Round(time.Microsecond), cause(err))
}

func debugSession(event string, s *Session, err error) {
	if !debugOn() || s == nil {
		return
	}
	transport := "quic"
	if s.local != nil {
		transport = "unix"
	}
	logsub.Debugf(logsub.SFCP, "SFCP session %s: transport=%s peer=%s name=%s member=%t result=%s",
		event, transport, peerKey(s.peer.Key), nodeid.Label(s.peer.ID), s.peer.Member, cause(err))
}

func debugDial(peer Peer, took time.Duration, err error) {
	if !debugOn() {
		return
	}
	logsub.Debugf(logsub.SFCP, "SFCP dial: peer=%s name=%s took=%s result=%s",
		peerKey(peer.Key), peer.ID, took.Round(time.Microsecond), cause(err))
}
