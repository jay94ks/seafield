// SPDX-License-Identifier: Apache-2.0

package access

import (
	"encoding/json"
	"errors"
	"testing"
)

func pairToken(id string, tenants ...string) Credential {
	v := compatToken(id, []string{"registry"}, tenants...)
	v.TokenFormat = CompatTokenPair
	return v
}

func pairOf(t *testing.T, c Catalog, user, id string) Credential {
	t.Helper()
	for _, v := range mustUser(t, c, user).Credentials {
		if v.ID == id {
			return v
		}
	}
	t.Fatal("no credential", id)
	return Credential{}
}

// Pair tokens: only a catalog with WithCompatPairs (every entry in 0.1.0)
// adds one, its refresh lifetime is the cluster's from the entry's time and
// a client cannot set it; a later policy change leaves it. A rotation moves
// the digest and only that credential's revision; the same rotation again
// is a retry with no write; the old refresh with another next refresh turns
// the token off with a reason; a refresh that is neither is unknown; an
// expired or turned-off one is refused; the catalog finds a token by its
// current or previous refresh on any account.
func TestCompatPairAddRotateRetryReuseAndUnknown(t *testing.T) {
	c := compatCatalog(t).WithCompatTokens()
	if _, err := addToken(c, "alice", "alice", 100, pairToken("ci", "first")); !errors.Is(err, ErrInvalid) {
		t.Fatal("pair added without v4", err)
	}
	c = c.WithCompatPairs()
	set := pairToken("ci", "first")
	set.RefreshExpiresAt = 999999
	if _, err := addToken(c, "alice", "alice", 100, set); !errors.Is(err, ErrInvalid) {
		t.Fatal("client-set refresh expiry accepted", err)
	}
	set = pairToken("ci", "first")
	set.PreviousDigest = tokenDigest("p")
	if _, err := addToken(c, "alice", "alice", 100, set); !errors.Is(err, ErrInvalid) {
		t.Fatal("client-set previous digest accepted", err)
	}
	c = noErr(addToken(c, "alice", "alice", 100, pairToken("ci", "first")))
	v := pairOf(t, c, "alice", "ci")
	if v.RefreshExpiresAt != 100+86400 || v.PreviousDigest != "" {
		t.Fatal("refresh expiry", v.RefreshExpiresAt)
	}
	secs := func(n int64) *int64 { return &n }
	c = noErr(c.SetAccessPolicy("admin", 0, AccessPolicyChange{RefreshTokenSeconds: secs(7200)}))
	if pairOf(t, c, "alice", "ci").RefreshExpiresAt != 100+86400 {
		t.Fatal("a policy change moved an issued refresh")
	}
	if _, _, ok := c.CompatPairByRefresh(tokenDigest("ci")); !ok {
		t.Fatal("pair not found by refresh")
	}

	r1 := CompatRefresh{User: "alice", Credential: "ci", Old: tokenDigest("ci"), Next: tokenDigest("r1"), At: 200}
	rotated, outcome, err := c.RotateCompatRefresh(r1)
	if err != nil || outcome != RefreshRotated {
		t.Fatal("rotate", outcome, err)
	}
	after := pairOf(t, rotated, "alice", "ci")
	if after.TokenDigest != r1.Next || after.PreviousDigest != r1.Old || after.RefreshExpiresAt != 200+7200 || after.Revision != rotated.Revision() || after.Revision == v.Revision {
		t.Fatal("rotation fields", after, rotated.Revision(), v.Revision)
	}
	if _, _, ok := rotated.CompatPairByRefresh(r1.Old); !ok {
		t.Fatal("previous refresh not found (reuse could not be noticed)")
	}
	if _, _, err = rotated.CompatCredential("alice", "ci", v.Revision, "registry", 200); err == nil {
		t.Fatal("access from before the rotation still valid")
	}

	// The same rotation again (an answer that was lost): no write.
	again, outcome, err := rotated.RotateCompatRefresh(r1)
	if err != nil || outcome != RefreshRetried || again.Revision() != rotated.Revision() {
		t.Fatal("retry", outcome, err)
	}
	// Neither current nor previous.
	if _, _, err = rotated.RotateCompatRefresh(CompatRefresh{User: "alice", Credential: "ci", Old: tokenDigest("zz"), Next: tokenDigest("r9"), At: 200}); !errors.Is(err, ErrCompatRefreshUnknown) {
		t.Fatal("unknown refresh", err)
	}
	if _, _, err = rotated.RotateCompatRefresh(CompatRefresh{User: "alice", Credential: "nope", Old: r1.Next, Next: tokenDigest("r9"), At: 200}); !errors.Is(err, ErrCompatRefreshUnknown) {
		t.Fatal("unknown credential", err)
	}
	// The current refresh past its expiry.
	if _, _, err = rotated.RotateCompatRefresh(CompatRefresh{User: "alice", Credential: "ci", Old: r1.Next, Next: tokenDigest("r2"), At: 200 + 7200}); !errors.Is(err, ErrCompatRefreshExpired) {
		t.Fatal("expired refresh", err)
	}

	// The old refresh with another next refresh: stolen; turned off.
	reused, outcome, err := rotated.RotateCompatRefresh(CompatRefresh{User: "alice", Credential: "ci", Old: r1.Old, Next: tokenDigest("thief"), At: 300})
	if err != nil || outcome != RefreshReused {
		t.Fatal("reuse", outcome, err)
	}
	off := pairOf(t, reused, "alice", "ci")
	if off.Enabled || off.DisabledReason != CompatRefreshReused || off.DisabledAt != 300 || off.TokenDigest != r1.Next {
		t.Fatal("reuse did not turn it off", off)
	}
	if _, _, err = reused.CompatCredential("alice", "ci", off.Revision, "registry", 300); err == nil {
		t.Fatal("turned-off pair usable")
	}
	// Once off, neither the thief nor the owner rotates it.
	for _, r := range []CompatRefresh{
		{User: "alice", Credential: "ci", Old: r1.Next, Next: tokenDigest("r3"), At: 300},
		{User: "alice", Credential: "ci", Old: r1.Old, Next: r1.Next, At: 300},
	} {
		if _, _, err = reused.RotateCompatRefresh(r); !errors.Is(err, ErrCredentialSuspended) {
			t.Fatal("rotated a turned-off pair", err)
		}
	}
	// The reason round-trips and is only valid on a turned-off pair.
	raw, err := reused.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(raw); err != nil {
		t.Fatal("decode reused", err)
	}
	bad := off
	bad.Enabled = true
	if validDisabledReason(bad) {
		t.Fatal("reason on an enabled pair")
	}
	bad = compatToken("b", []string{"registry"})
	bad.Enabled, bad.DisabledReason, bad.DisabledAt = false, CompatRefreshReused, 1
	if validDisabledReason(bad) {
		t.Fatal("reason on a bearer token")
	}
	var public PublicUser
	if raw, err = json.Marshal(PublicUserOf(mustUser(t, reused, "alice"))); err != nil || json.Unmarshal(raw, &public) != nil {
		t.Fatal("public user", err)
	}
}

// A compat token digest names one token cluster-wide: the token endpoint
// finds a pair by its refresh alone, so neither a new token nor a rotation
// may take a digest another account holds as current or previous. Else an
// account could set its next refresh to another's and make that account's
// exchange rotate (and answer with) the wrong token.
func TestCompatPairDigestsAreClusterWide(t *testing.T) {
	c := compatCatalog(t).WithCompatTokens().WithCompatPairs()
	c = noErr(addToken(c, "alice", "alice", 100, pairToken("ci", "first")))
	alice := pairOf(t, c, "alice", "ci")
	// An entry with v3 only replays as written then: the digest is checked
	// within the account.
	v3 := pairToken("ci", "first")
	v3.TokenFormat = CompatTokenBearer
	if _, err := addToken(c.withoutCompatPairs(), "viewer", "viewer", 100, v3); err != nil {
		t.Fatal("a v3 entry checked other accounts", err)
	}
	// The same digest on another account, as a pair or a bearer.
	copied := pairToken("ci", "first")
	if _, err := addToken(c, "viewer", "viewer", 100, copied); !errors.Is(err, ErrConflict) {
		t.Fatal("another account took a pair's digest", err)
	}
	copied.TokenFormat = CompatTokenBearer
	if _, err := addToken(c, "viewer", "viewer", 100, copied); !errors.Is(err, ErrConflict) {
		t.Fatal("a bearer took a pair's digest", err)
	}
	other := pairToken("ci", "first")
	other.TokenDigest = tokenDigest("viewer-r0")
	c = noErr(addToken(c, "viewer", "viewer", 100, other))
	// viewer cannot rotate onto alice's current refresh...
	if _, _, err := c.RotateCompatRefresh(CompatRefresh{User: "viewer", Credential: "ci", Old: tokenDigest("viewer-r0"), Next: alice.TokenDigest, At: 101}); !errors.Is(err, ErrConflict) {
		t.Fatal("rotated onto another account's refresh", err)
	}
	// ...nor onto its previous one once alice has rotated.
	c, _, err := c.RotateCompatRefresh(CompatRefresh{User: "alice", Credential: "ci", Old: alice.TokenDigest, Next: tokenDigest("alice-r1"), At: 102})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.RotateCompatRefresh(CompatRefresh{User: "viewer", Credential: "ci", Old: tokenDigest("viewer-r0"), Next: alice.TokenDigest, At: 103}); !errors.Is(err, ErrConflict) {
		t.Fatal("rotated onto another account's previous refresh", err)
	}
	// So each refresh finds its own account's token.
	for user, refresh := range map[string]string{"alice": tokenDigest("alice-r1"), "viewer": tokenDigest("viewer-r0")} {
		if u, v, found := c.CompatPairByRefresh(refresh); !found || u.ID != user || v.ID != "ci" {
			t.Fatal("found", user, u.ID, v.ID, found)
		}
	}
}

func (c Catalog) withoutCompatPairs() Catalog {
	c.compatPairs = false
	return c
}
