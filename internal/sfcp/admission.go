// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"crypto/ed25519"
	"errors"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

var ErrAdmission = errors.New("SFCP identity or purpose denied")

// ErrPeerKeyChanged is a dial whose peer answered with another key than
// the one this side expects for it: the node rotated its key or was
// reinstalled, or something else answers at its endpoint. The handshake
// fails either way; the error only lets callers say which key to check.
var ErrPeerKeyChanged = errors.New("SFCP peer answered with another key")

// Admission refusal reasons (devel/design/diagnostics.md C2): which check
// refused. An error with one of them is still ErrAdmission (errors.Is) and
// prints the same text, so callers and peers see nothing new; the refusing
// server logs the reason (serverFailure why=).
const (
	AdmitUnknownPurpose = "unknown-purpose"   // the purpose/kind is not in the frame table
	AdmitWrongChannel   = "wrong-channel"     // early data, or datagram vs stream mismatch, or the stream's purpose differs
	AdmitNotAuthed      = "not-authenticated" // no handshake yet, or the policy is for another key
	AdmitPurposeDenied  = "purpose-denied"    // the peer's current policy does not allow this purpose
	AdmitFeatureMissing = "feature-missing"   // the common feature set lacks what this purpose needs
	AdmitUnknownPeer    = "unknown-peer"      // the key is not a member or approved joiner for this purpose
	AdmitTransit        = "transit-class"     // a transit session does not carry this purpose or network under its permit
	AdmitLocalOnly      = "local-only"        // the unix socket does not carry this purpose
	AdmitHandshakeAgain = "handshake-again"   // a second handshake on an authenticated session
	AdmitBadProof       = "bad-proof"         // the handshake proof, binding or approval failed
)

type admissionRefusal string

func (r admissionRefusal) Error() string        { return ErrAdmission.Error() }
func (r admissionRefusal) Is(target error) bool { return target == ErrAdmission }

func refuseAdmission(why string) error { return admissionRefusal(why) }

// AdmissionReason is the Admit* reason of err, or "" when err carries none.
func AdmissionReason(err error) string {
	var r admissionRefusal
	if errors.As(err, &r) {
		return string(r)
	}
	return ""
}

type Identity [32]byte
type Binding struct {
	Key, TLSKey        Identity
	Cluster, Challenge [32]byte
	Signature          []byte
}
type Policy struct {
	Key                                                     Identity
	Manage, Read, Respond, Member, Snapshot, Report, Tunnel bool
	UserAuth                                                bool
	// Replicate admits an approved joining key only to Raft/Snapshot. It is
	// distinct from installed membership and never grants relay/data rights.
	Replicate bool
}
type Gate struct {
	cluster, challenge [32]byte
	key                Identity
	authenticated      bool
	// features are what the peer announced in its handshake hello; frames
	// whose purpose/kind needs more are refused.
	features buildinfo.Features
	// own is this node's announced feature set.
	own buildinfo.Features
	// version is the build version the peer announced (tag 128), "" when
	// none.
	version string
	// common is features ∩ own, computed once at the handshake
	// (setPeerFeatures) so frames are checked without decoding sets.
	common buildinfo.Features
}

// setPeerFeatures records what the peer announced and the common set.
func (g *Gate) setPeerFeatures(f buildinfo.Features) {
	g.features, g.common = f, f.And(g.own)
}

func NewGate(cluster, challenge [32]byte) (*Gate, error) {
	if cluster == [32]byte{} || challenge == [32]byte{} {
		return nil, ErrAdmission
	}
	return &Gate{cluster: cluster, challenge: challenge}, nil
}
func ProofBytes(key Identity, cluster, challenge [32]byte) []byte {
	b := append([]byte("sfc-go-auth-1"), key[:]...)
	b = append(b, cluster[:]...)
	return append(b, challenge[:]...)
}

// TLS binding and current public-key approval come from real adapters. This
// verifies the application proof only; it does not establish TLS or quorum.
func (g *Gate) Authenticate(b Binding, approved bool) error {
	if g.authenticated || !approved || b.Key == (Identity{}) || b.Key != b.TLSKey || b.Cluster != g.cluster || b.Challenge != g.challenge || !ed25519.Verify(ed25519.PublicKey(b.Key[:]), ProofBytes(b.Key, b.Cluster, b.Challenge), b.Signature) {
		return refuseAdmission(AdmitBadProof)
	}
	g.key = b.Key
	g.authenticated = true
	return nil
}

// Admit takes CURRENT policy each time; a prior grant is never cached forever.
// The caller also binds one purpose to each stream and enforces queue/deadline.
func (g *Gate) Admit(f Frame, p Policy, earlyData, datagram bool) error {
	k, known := kindOf(f.Purpose, f.Kind)
	if !known {
		return refuseAdmission(AdmitUnknownPurpose)
	}
	if earlyData || datagram != isDatagram(f.Purpose) {
		return refuseAdmission(AdmitWrongChannel)
	}
	if f.Purpose == Handshake {
		if g.authenticated {
			return refuseAdmission(AdmitHandshakeAgain)
		}
		return nil
	}
	if !g.authenticated || p.Key != g.key {
		return refuseAdmission(AdmitNotAuthed)
	}
	if k.allow == nil || !k.allow(p) {
		return refuseAdmission(AdmitPurposeDenied)
	}
	if needs := needsOf(f.Purpose, f.Kind); len(needs) > 0 && !g.common.Meets(needs...) {
		return refuseAdmission(AdmitFeatureMissing)
	}
	return nil
}
func (g *Gate) AdmitOn(stream Purpose, f Frame, p Policy, earlyData, datagram bool) error {
	if f.Purpose != stream {
		return refuseAdmission(AdmitWrongChannel)
	}
	return g.Admit(f, p, earlyData, datagram)
}

// isDatagram reports whether p travels as QUIC DATAGRAMs only.
func isDatagram(p Purpose) bool {
	s, ok := purposes[p]
	return ok && s.shape == ShapeDatagram
}
