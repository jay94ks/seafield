// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A node asked about itself answers with its own signature, for the new
// cluster and the export the question named, and says why when it cannot look
// (no engine): the answer is a verifiable refusal, not an error.
func TestRequestAdoptCheckLocalIsSignedAndBound(t *testing.T) {
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	cluster := [32]byte{4}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: cluster}}
	q := api.AdoptCheckQuery{Node: "node-a", Native: "sfc-volume-old", Owner: "oldcluster/oldkey", ExportDigest: [32]byte{9}}
	got, err := r.requestAdoptCheck(context.Background(), q, id.Public)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Check
	if adopt.Verify(c) != nil || c.Node != id.Public || c.Cluster != cluster || c.ExportDigest != q.ExportDigest || c.Kind != adopt.KindVolumeManaged || c.Subject != q.Native {
		t.Fatalf("%+v", c)
	}
	if c.Verdict != adopt.VerdictRefused || c.Reason == "" {
		t.Fatalf("a node with no engine said %q", c.Verdict)
	}
	if c.Expect != adopt.VolumeValue(q.Native, q.Owner) {
		t.Fatal("the check expects another volume than the one asked about")
	}
}

// A refusal says why in the log, once per reason: the same reason repeating
// is one line, a different one is another, and the answer is a bare
// admission error that carries no value.
func TestAdoptCheckRefusalIsLoggedOncePerReason(t *testing.T) {
	log := logtest.Start(t)
	for i := 0; i < 5; i++ {
		if err := adoptCheckRefused("asker", "the asking node is not a voter"); !errors.Is(err, sfcp.ErrAdmission) {
			t.Fatal(err)
		}
	}
	_ = adoptCheckRefused("cluster", "the question is for another cluster")
	if n := log.Count("the asking node is not a voter"); n != 1 {
		t.Fatalf("%d lines for one repeated reason", n)
	}
	if n := log.Count("another cluster"); n != 1 {
		t.Fatalf("%d lines for the second reason", n)
	}
}
