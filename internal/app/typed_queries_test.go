// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
)

// Typed methods (R09) go through the same session, relay and leader path:
// both voters answer.
func TestTypedCertificateAndVPSQueriesOnEveryVoter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedVoters(t, ctx, t.TempDir(), admin, 2)
	for i := range m.Nodes {
		if _, err := m.client.QueryCertificates(ctx, m.Peer(i), m.session, control.CertificateQuery{}); err != nil {
			t.Fatal("typed certificates query", i, err)
		}
		if _, err = m.client.QueryVPS(ctx, m.Peer(i), m.session, control.VPSQuery{}); err != nil {
			t.Fatal("typed vps query", i, err)
		}
		// A malformed selector is refused before it is sent.
		if _, err = m.client.QueryCertificates(ctx, m.Peer(i), m.session, control.CertificateQuery{After: strings.Repeat("x", 600)}); err == nil {
			t.Fatal("oversized cursor accepted", i)
		}
	}
}
