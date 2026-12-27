// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/workload"
)

// A takeover closes the old inputs generation before the new one is published.
// The inputs key stays the new command's, whose revision the close runs under.
func TestProjectionStorePublishesAfterTheReplacedGenerationWasClosed(t *testing.T) {
	for name, stuck := range map[string]bool{"closed aside": false, "record left retiring": true} {
		t.Run(name, func(t *testing.T) {
			f, b, stage, gate := projectionFixture(t)
			defer stage.Destroy()
			ctx := context.Background()
			m, err := OpenProjections(filepath.Join(t.TempDir(), "inputs"), f.cluster, b.d.Needs.Use.NodeKey, 4096, gate)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = m.Close() }()
			ref, err := m.Publish(ctx, b, stage, 1, 2)
			if err != nil {
				t.Fatal(err)
			}
			n := b.d.Needs
			n.Generation++
			next := f.reserve(n).Bindings[0]
			nextStage, err := next.Materialize(f.bindings, f.c, f.trees, f.a, f.v, 100, f.values(n), 4096)
			if err != nil {
				t.Fatal(err)
			}
			defer nextStage.Destroy()
			drain := m.DrainReplaced
			if stuck {
				drain = m.Drain
			}
			if err = drain(ctx, ref, 2); err != nil {
				t.Fatal(err)
			}
			nextRef, err := m.Publish(ctx, next, nextStage, 2, 2)
			if err != nil {
				t.Fatal("the next generation is refused", err)
			}
			if ready, err := m.Ready(ctx, nextRef); err != nil || !ready {
				t.Fatal("next generation not ready", err)
			}
			if _, err = m.journal.Read(workload.ParkedKey(ref.Key, ref.Generation)); err != nil {
				t.Fatal("the replaced generation has no record of its own", err)
			}
			if gone, err := m.Gone(ref); err != nil || !gone {
				t.Fatal("the replaced generation is not gone", gone, err)
			}
		})
	}
}

// A generation that was never published here is gone, and closes with its
// binding's grants.
func TestProjectionStoreClosesAGenerationItNeverPublished(t *testing.T) {
	f, b, stage, gate := projectionFixture(t)
	defer stage.Destroy()
	m, err := OpenProjections(filepath.Join(t.TempDir(), "inputs"), f.cluster, b.d.Needs.Use.NodeKey, 4096, gate)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	ref := projectionReference(b.projectionView())
	if gone, err := m.Gone(ref); err != nil || !gone {
		t.Fatal("never published is not gone", gone, err)
	}
	proof, err := m.UnpublishedClosure(b, ref.Key, f.na)
	if err != nil || len(proof.Secrets) == 0 || len(proof.Secrets) != len(b.projectionView().Grants()) {
		t.Fatal("no closure for a generation never published", len(proof.Secrets), err)
	}
	if _, err = m.Publish(context.Background(), b, stage, 1, 2); err != nil {
		t.Fatal(err)
	}
	if _, err = m.UnpublishedClosure(b, ref.Key, f.na); err == nil {
		t.Fatal("closed a published generation as never published")
	}
}
