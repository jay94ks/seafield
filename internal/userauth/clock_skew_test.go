// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A session issued by a node whose clock runs a little ahead of the
// client's (ordinary NTP drift, WSL) is accepted; one from far in the future
// is not.
func TestSessionFromSlightlyFastIssuerClockIsAccepted(t *testing.T) {
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	issuerPublic, issuerPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := Client{Self: self, Cluster: [32]byte{1}, Peers: []sfcp.Peer{{ID: "node-a", Policy: sfcp.Policy{Key: sfcp.Identity(issuerPublic)}}}}
	now := time.Now().Unix()
	signed := func(issuedAt int64) access.Session {
		s := access.Session{Schema: 1, ID: "s1", Cluster: c.Cluster, User: "u1", Credential: "key", AccountRevision: 1, Key: self.Public, Issuer: [32]byte(issuerPublic), IssuerEpoch: 1, IssuedAt: issuedAt, ExpiresAt: issuedAt + 600}
		s.Signature = ed25519.Sign(issuerPrivate, access.SessionBytes(s))
		return s
	}
	// The client does not know the cluster's window before it asks (Prepare
	// checks it with the server's time), so it allows the widest one.
	for _, ahead := range []int64{0, 1, 2, access.ClockSkewDefaultSeconds, access.ClockSkewMaxSeconds} {
		if err := c.verifyAt(signed(now+ahead), now); err != nil {
			t.Fatalf("issuer %ds ahead refused: %v", ahead, err)
		}
	}
	if c.verifyAt(signed(now+access.ClockSkewMaxSeconds+1), now) == nil {
		t.Fatal("a session from beyond the skew allowance was accepted")
	}
}

// Prepare refuses to sign when this computer's clock is off from the
// answering server's by more than the cluster's window, and says by how
// much and which way (devel/design/clock-skew.md).
func TestCheckClockRefusesBeyondWindow(t *testing.T) {
	local := time.Unix(1_000_000, 0)
	reply := func(serverOffset time.Duration, window int64) api.WhoamiReply {
		return api.WhoamiReply{Now: local.Add(serverOffset).UnixMilli(), ClockSkew: window}
	}
	for _, offset := range []time.Duration{0, 59 * time.Second, -59 * time.Second, 60 * time.Second} {
		if err := checkClock(reply(offset, 60), local, local); err != nil {
			t.Fatalf("offset %s refused: %v", offset, err)
		}
	}
	err := checkClock(reply(90*time.Second, 60), local, local)
	var skew *ClockSkewError
	if !errors.As(err, &skew) || skew.Skew != 90*time.Second || !strings.Contains(err.Error(), "clock is 1m30s behind the cluster's, and the cluster allows 1m0s") {
		t.Fatalf("90s behind: %v", err)
	}
	if err = checkClock(reply(-90*time.Second, 60), local, local); !errors.As(err, &skew) || !strings.Contains(err.Error(), "1m30s ahead of the cluster's") {
		t.Fatalf("90s ahead: %v", err)
	}
	// A wider cluster window accepts it; the round trip is not counted as skew.
	if err = checkClock(reply(90*time.Second, 120), local, local); err != nil {
		t.Fatal(err)
	}
	if err = checkClock(reply(66*time.Second, 60), local.Add(-5*time.Second), local.Add(5*time.Second)); err == nil {
		t.Fatal("61s past the reply's arrival accepted")
	}
	if err = checkClock(reply(-65*time.Second, 60), local.Add(-10*time.Second), local); err != nil {
		t.Fatalf("server time within the round trip refused: %v", err)
	}
	// An old server sends no time: nothing to compare.
	if err = checkClock(api.WhoamiReply{}, local, local); err != nil {
		t.Fatal(err)
	}
}
