// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
)

// A node that rotated its key answers its endpoint with the new key while
// the dialer still expects the old one: the dial fails as before, and the
// error says the key differs instead of only "closed".
func TestDialToAnotherKeySaysKeyChanged(t *testing.T) {
	server, client, _, _ := u0UnixPair(t)
	if err := server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	old, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(old.Private)
	stale := Peer{ID: "server", Endpoint: server.Addr().String(), Policy: Policy{Key: Identity(old.Public), Respond: true}}
	lookup := client.lookup
	client.lookup = func(key Identity) (Peer, bool) {
		if key == stale.Key {
			return stale, true
		}
		return lookup(key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	_, err = client.Dial(ctx, stale)
	if !errors.Is(err, ErrPeerKeyChanged) {
		t.Fatalf("dial = %v, want ErrPeerKeyChanged", err)
	}
	if got := TransportErrorCause(err); got != "key-changed" {
		t.Fatalf("cause = %q", got)
	}
}
