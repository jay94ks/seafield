// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/sha256"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

// typedRequest is m's wire request with p as Params.
func typedRequest[P, R any](t *testing.T, m api.Method[P, R], p P) Request {
	t.Helper()
	r, err := paramsRequest(m, p)
	if err != nil {
		t.Fatal(err)
	}
	r.Schema, r.Nonce = 1, [32]byte{1}
	return r
}

func TestCDReadSelectorsCannotBorrowMutationOrAnotherMethod(t *testing.T) {
	for _, base := range []Request{
		typedRequest(t, api.AppCDHistoryMethod, api.AppCDHistoryQuery{Tenant: "tenant", App: "app"}),
		typedRequest(t, api.AppCDDiffMethod, api.AppCDDiffQuery{Tenant: "tenant", Read: control.AppCDReadRequest{App: "app"}}),
	} {
		if !base.validShape() || !base.validQuerySelectors() {
			t.Fatal("valid CD read rejected", base.Method)
		}
		for _, alter := range []func(*Request){} {
			r := base
			alter(&r)
			if r.validShape() {
				t.Fatal("foreign selector accepted", base.Method)
			}
		}
		foreign := base
		foreign.Method = "tasks"
		if foreign.validShape() {
			t.Fatal("CD read payload accepted by tasks")
		}
	}
	if (api.AppCDHistoryQuery{App: "app"}).Valid() || (api.AppCDDiffQuery{Tenant: "tenant", Read: control.AppCDReadRequest{App: "app", Part: 1}}).Valid() {
		t.Fatal("CD read without a tenant or an unpinned part accepted")
	}
}

func TestCDSnapshotCollectorRejectsChangedDigestAndExactPartLength(t *testing.T) {
	raw := make([]byte, deployment.ArtifactPartBytes+2)
	digest := sha256.Sum256(raw)
	read := func(part int, want [32]byte) (*control.AppCDSnapshotPart, error) {
		start := part * deployment.ArtifactPartBytes
		return &control.AppCDSnapshotPart{Schema: 1, Tenant: "tenant", App: "app", Kind: "diff", Part: part, Length: len(raw), Digest: digest, Data: raw[start:min(start+deployment.ArtifactPartBytes, len(raw))]}, nil
	}
	collected, err := collectCDSnapshot("tenant", "app", "diff", read)
	if err != nil || len(collected) != len(raw) {
		t.Fatal(err)
	}
	if _, err = collectCDSnapshot("tenant", "app", "diff", func(i int, d [32]byte) (*control.AppCDSnapshotPart, error) {
		p, e := read(i, d)
		if i == 1 {
			p.Digest = [32]byte{1}
		}
		return p, e
	}); err == nil {
		t.Fatal("mixed snapshot accepted")
	}
	if _, err = collectCDSnapshot("tenant", "app", "diff", func(i int, d [32]byte) (*control.AppCDSnapshotPart, error) {
		p, e := read(i, d)
		p.Data = p.Data[:len(p.Data)-1]
		return p, e
	}); err == nil {
		t.Fatal("short part accepted")
	}
}
