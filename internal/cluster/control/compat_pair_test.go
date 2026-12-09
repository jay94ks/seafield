// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

var pairsOn = buildinfo.Features{}

func seedDigest(seed string) string {
	d := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(d[:])
}

func (f *nodeStorageFixture) refreshReport(key ed25519.PrivateKey, r CompatRefreshReport, features *buildinfo.Features, want state.Code) {
	f.t.Helper()
	r.Schema, r.Kind, r.Cluster, r.Reporter = 1, CompatRefreshKind, f.p.Cluster, [32]byte(key.Public().(ed25519.PublicKey))
	r.Epoch, r.User, r.Credential = f.s.ModuleEpoch(), "manager", "ci"
	if r.RootRevision == 0 {
		r.RootRevision = f.s.Object(CatalogKey).Revision
	}
	if r.At == 0 {
		r.At = 10
	}
	r.Signature = ed25519.Sign(key, CompatRefreshReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	if features != nil {
		cmd.Features = *features
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != want {
		f.t.Fatal(r.Old[:6], r.Next[:6], result.Code, want, err)
	}
	f.s = next
}

func (f *nodeStorageFixture) managerPair() access.Credential {
	f.t.Helper()
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	for _, v := range u.Credentials {
		if v.ID == "ci" {
			return v
		}
	}
	f.t.Fatal("no pair")
	return access.Credential{}
}

// Pair tokens through the reducer (a baseline action, no feature named): a
// member reports a rotation, the same one again applies
// with nothing new, a refresh that is neither gets the typed
// COMPAT_REFRESH_UNKNOWN with no write, only a member may report, and the
// old refresh with another next refresh turns the token off.
func TestCompatPairEntriesAndRotationReports(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	_, v := newToken(t, "ci")
	v.TokenFormat, v.TokenDigest = access.CompatTokenPair, seedDigest("r0")
	f.features = pairsOn
	f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: v}, state.Applied)
	if got := f.managerPair(); got.RefreshExpiresAt != 2+access.RefreshTokenDefaultSeconds {
		t.Fatal("refresh expiry from the entry's time", got.RefreshExpiresAt)
	}

	f.refreshReport(f.manager, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("r1")}, nil, state.Forbidden)
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("zz"), Next: seedDigest("r1")}, nil, state.CompatRefreshUnknown)
	before := f.managerPair().Revision
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("r1")}, nil, state.Applied)
	if got := f.managerPair(); got.TokenDigest != seedDigest("r1") || got.PreviousDigest != seedDigest("r0") || got.Revision == before {
		t.Fatal("rotation", got)
	}
	rotated := f.managerPair().Revision
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("r1"), At: 11}, nil, state.Applied)
	if f.managerPair().Revision != rotated {
		t.Fatal("a retried rotation moved the credential")
	}
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("thief"), At: 12}, nil, state.Applied)
	if got := f.managerPair(); got.Enabled || got.DisabledReason != access.CompatRefreshReused || got.DisabledAt != 12 {
		t.Fatal("reuse did not turn it off", got)
	}
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r1"), Next: seedDigest("r2"), At: 13}, nil, state.Forbidden)
}

// A rotation report names the catalog root it was settled on. When another
// catalog write lands first the report is refused with no write, and the
// node sends it again on the newer root (compatRefreshExchange); being the
// same Old and Next it then applies once.
func TestCompatPairReportOnAMovedCatalog(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	f.features = pairsOn
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	_, v := newToken(t, "ci")
	v.TokenFormat, v.TokenDigest = access.CompatTokenPair, seedDigest("r0")
	f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: v}, state.Applied)
	stale := f.s.Object(CatalogKey).Revision
	// Another catalog write (a bearer token here) lands first.
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	_, other := newToken(t, "other")
	f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: other}, state.Applied)
	before := f.managerPair()
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("r1"), RootRevision: stale}, nil, state.ConditionFailed)
	if got := f.managerPair(); got.TokenDigest != before.TokenDigest || got.Revision != before.Revision {
		t.Fatal("a refused report wrote", got)
	}
	f.refreshReport(f.node, CompatRefreshReport{Old: seedDigest("r0"), Next: seedDigest("r1")}, nil, state.Applied)
	if got := f.managerPair(); got.TokenDigest != seedDigest("r1") || got.PreviousDigest != seedDigest("r0") {
		t.Fatal("the resent report did not rotate", got)
	}
}
