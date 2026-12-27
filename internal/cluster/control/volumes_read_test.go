// SPDX-License-Identifier: Apache-2.0

package control

import (
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestReadOnlyVolumesEqualsADecodeAndIsShared(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", App: deployment.StandaloneScopeName("tenant", "debug"), ID: "data", Generation: 1}
	f.apply("vol", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	volumesRead.Store(nil)
	first, err := f.p.readOnlyVolumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	want, err := f.p.Volumes(f.s)
	if err != nil || !reflect.DeepEqual(first, want) {
		t.Fatal("the shared book differs from a decode", err)
	}
	decodes := volumesDecoded.Load()
	for i := 0; i < 20; i++ {
		again, err := f.p.readOnlyVolumes(f.s)
		if err != nil || again.Revision != first.Revision {
			t.Fatal(again.Revision, err)
		}
	}
	if volumesDecoded.Load() != decodes {
		t.Fatalf("unchanged objects decoded the book again %d times", volumesDecoded.Load()-decodes)
	}
}

func TestReadOnlyVolumesDecodesAgainWhenAnInputChanges(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", App: deployment.StandaloneScopeName("tenant", "debug"), ID: "data", Generation: 1}
	volumesRead.Store(nil)
	before, err := f.p.readOnlyVolumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := before.Volume(scope); found {
		t.Fatal("the volume exists before it is created")
	}
	// A change of the volume book itself.
	f.apply("vol", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	after, err := f.p.readOnlyVolumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := after.Volume(scope); !found || after.Revision == before.Revision {
		t.Fatal("a changed volume book was answered from the book before it", after.Revision, before.Revision)
	}
}

func TestReadOnlyVolumesIsKeptPerPolicyAndNeverCachesARefusal(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	volumesRead.Store(nil)
	if _, err := f.p.readOnlyVolumes(f.s); err != nil {
		t.Fatal(err)
	}
	other := f.p
	other.Cluster[0] ^= 1
	if _, err := other.readOnlyVolumes(f.s); err == nil {
		// A policy of another cluster must not be answered with this book.
		got, _ := other.Volumes(f.s)
		cached, _ := other.readOnlyVolumes(f.s)
		if !reflect.DeepEqual(got, cached) {
			t.Fatal("a book of another policy was reused")
		}
	}
	if c := volumesRead.Load(); c != nil && c.policy != other.ID() && c.policy != f.p.ID() {
		t.Fatal("the kept book names a policy that read nothing")
	}
}

func TestAppTaskMaterialRowsShareNothingWithTheBook(t *testing.T) {
	n := volumes.NativeReady{Signature: []byte{1, 2, 3}}
	c := cloneNative(n)
	c.Signature[0] = 9
	if n.Signature[0] != 1 {
		t.Fatal("a copied row shares its signature with the book")
	}
}

func TestReadOnlyVolumesInputsAreTheVolumesStageInputs(t *testing.T) {
	for _, c := range validateChecks {
		if c.name == "volumes" {
			if !reflect.DeepEqual(c.inputs, volumesReadInputs.inputs) {
				t.Fatalf("the shared book is keyed on %v, the volumes stage reads %v", volumesReadInputs.inputs, c.inputs)
			}
			return
		}
	}
	t.Fatal("no volumes stage")
}

func BenchmarkVolumesDecodeVersusShared(b *testing.B) {
	t := &testing.T{}
	f := managedDNSTaskCoreFixture(t)
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", App: deployment.StandaloneScopeName("tenant", "debug"), ID: "data", Generation: 1}
	f.apply("vol", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.p.Volumes(f.s); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("shared", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.p.readOnlyVolumes(f.s); err != nil {
				b.Fatal(err)
			}
		}
	})
}
