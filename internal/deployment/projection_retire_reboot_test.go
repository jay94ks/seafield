// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRetiringInputsAfterAReboot(t *testing.T) {
	f, b, stage, gate := projectionFixture(t)
	defer stage.Destroy()
	ctx := context.Background()
	base := t.TempDir()
	root, values := filepath.Join(base, "inputs"), filepath.Join(base, "inputs-memory")
	m, err := OpenProjectionsWithValues(root, values, f.cluster, b.d.Needs.Use.NodeKey, 4096, gate)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := m.Publish(ctx, b, stage, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	consumer, key := projectionConsumer(t, f, b)
	if _, err = m.AcquireInputs(ctx, ref, consumer, key, ref.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err = m.RetiringInputs(ctx, ref, consumer, key, ref.Generation); err != nil {
		t.Fatal("before the reboot", err)
	}
	m.Close()
	if err = os.RemoveAll(values); err != nil {
		t.Fatal(err)
	}
	if m, err = OpenProjectionsWithValues(root, values, f.cluster, b.d.Needs.Use.NodeKey, 4096, gate); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	l, err := m.RetiringInputs(ctx, ref, consumer, key, ref.Generation)
	if err != nil {
		t.Fatal("after the reboot", err)
	}
	for _, file := range l.Files {
		if !file.Lost {
			t.Fatal("a lease after a reboot names a file it did not read")
		}
	}
	if _, err = m.InspectInputs(ctx, ref, consumer, key, ref.Generation); err == nil {
		t.Fatal("a lost value was handed to a container that goes on")
	}
	if err = m.ReturnInputs(ref, consumer, key, ref.Generation); err != nil {
		t.Fatal("return after the reboot", err)
	}
}
