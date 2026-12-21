// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/volume"
)

// oldVolume is a volume an old cluster made: its name and owner label belong
// to the old cluster, and its directory is as the native spec wants.
func oldVolume(t *testing.T, f *nativeSDKFixture, s NativeSpec, name, owner string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, os.FileMode(s.Mode)); err != nil {
		t.Fatal(err)
	}
	f.volumes[name] = volume.Volume{Name: name, Driver: "local", Scope: "local", Mountpoint: dir,
		Labels: map[string]string{"org.sfc.owner": owner, "org.sfc.kind": "volume", "org.sfc.key": "old-key", "org.sfc.generation": "9", "org.sfc.spec": "00"}}
}

// An adopted volume is matched on the exact native name and old owner label a
// committed record names, and never created over; a volume with the same
// labels under another name, or one that is not adopted, is refused; with the
// record gone it is refused again.
func TestAdoptedNativeVolumeMatchesOnlyWhatTheRecordNames(t *testing.T) {
	ctx := context.Background()
	s := nativeTestSpec(t)
	const oldOwner = "oldcluster/oldnodekey"
	setup := func(t *testing.T) (*nativeSDKFixture, *NativeManager, string) {
		f := nativeSDK(t, s)
		f.volumes = map[string]volume.Volume{}
		m, err := OpenNative(filepath.Join(t.TempDir(), "native.db"), f.client)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		key, err := m.Desired(s, 1, 7, 3)
		if err != nil {
			t.Fatal(err)
		}
		return f, m, key
	}

	t.Run("adopted volume is taken over without creating", func(t *testing.T) {
		f, m, key := setup(t)
		oldVolume(t, f, s, "sfc-volume-old", oldOwner)
		m.SetAdopted(func(k string) (engine.AdoptedVolume, bool) {
			return engine.AdoptedVolume{Native: "sfc-volume-old", Owner: oldOwner}, k == key
		})
		if err := m.Step(ctx, key); err != nil {
			t.Fatalf("an adopted volume was refused: %v", err)
		}
		owner, scope, err := m.Owner(ctx, key)
		if err != nil || f.createCount() != 0 {
			t.Fatalf("owner %+v err %v creates %d", owner, err, f.createCount())
		}
		// Readiness and leases name the volume a new cluster would give, so
		// NativeReady.Verify is the same for an adopted volume; only the
		// engine is told the old name.
		if owner.Native == "sfc-volume-old" {
			t.Fatal("the owner carries the old engine name")
		}
		source, bind, err := m.MountSource(key, scope, owner, 7, "")
		if err != nil || bind || source != "sfc-volume-old" {
			t.Fatalf("mount source %q bind %v err %v", source, bind, err)
		}
	})

	t.Run("a named adopted volume that is absent is refused and not created", func(t *testing.T) {
		f, m, key := setup(t)
		m.SetAdopted(func(k string) (engine.AdoptedVolume, bool) {
			return engine.AdoptedVolume{Native: "sfc-volume-old", Owner: oldOwner}, k == key
		})
		if err := m.Step(ctx, key); err == nil || f.createCount() != 0 {
			t.Fatalf("a missing adopted volume was created over: err %v creates %d", err, f.createCount())
		}
	})

	t.Run("same labels under another native name is refused and nothing is created", func(t *testing.T) {
		f, m, key := setup(t)
		oldVolume(t, f, s, "sfc-volume-old", oldOwner)
		m.SetAdopted(func(string) (engine.AdoptedVolume, bool) {
			return engine.AdoptedVolume{Native: "sfc-volume-other", Owner: oldOwner}, true
		})
		if err := m.Step(ctx, key); err == nil {
			t.Fatal("a volume the record does not name was adopted")
		}
		if f.createCount() != 0 {
			t.Fatal("an adopted key was created over")
		}
	})

	t.Run("a different owner label than the record names is refused", func(t *testing.T) {
		f, m, key := setup(t)
		oldVolume(t, f, s, "sfc-volume-old", "someone/else")
		m.SetAdopted(func(string) (engine.AdoptedVolume, bool) {
			return engine.AdoptedVolume{Native: "sfc-volume-old", Owner: oldOwner}, true
		})
		if err := m.Step(ctx, key); err == nil || f.createCount() != 0 {
			t.Fatalf("a volume with another owner was adopted: %v", err)
		}
	})

	t.Run("a volume that is not adopted keeps its old labels refused", func(t *testing.T) {
		f, m, key := setup(t)
		r, err := m.View(key)
		if err != nil {
			t.Fatal(err)
		}
		_, id, err := (nativeDriver{engine: f.client}).parameters(key, reconcile.Operation{Kind: reconcile.Apply, Target: r.State.Desired.Resource})
		if err != nil {
			t.Fatal(err)
		}
		oldVolume(t, f, s, id.Name, oldOwner) // the new cluster's own name, old labels
		if err = m.Step(ctx, key); err == nil || f.createCount() != 0 {
			t.Fatalf("a non-adopted volume with old labels was accepted: %v", err)
		}
	})

	t.Run("with the record gone the old volume is not matched again", func(t *testing.T) {
		f, m, key := setup(t)
		oldVolume(t, f, s, "sfc-volume-old", oldOwner)
		on := true
		m.SetAdopted(func(string) (engine.AdoptedVolume, bool) {
			return engine.AdoptedVolume{Native: "sfc-volume-old", Owner: oldOwner}, on
		})
		if err := m.Step(ctx, key); err != nil {
			t.Fatal(err)
		}
		on = false
		if _, _, err := m.Owner(ctx, key); err == nil {
			t.Fatal("the old volume was still the owner after the record was removed")
		}
	})
}

// The node's check of a managed volume is read only and says exactly what it
// found: ok, absent, another owner, or a directory it cannot read.
func TestAdoptCheckManagedSaysWhatItFound(t *testing.T) {
	ctx := context.Background()
	s := nativeTestSpec(t)
	f := nativeSDK(t, s)
	f.volumes = map[string]volume.Volume{}
	m, err := OpenNative(filepath.Join(t.TempDir(), "native.db"), f.client)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var node [32]byte
	copy(node[:], pub)
	bind := adopt.Binding{Cluster: [32]byte{1}, ExportDigest: [32]byte{2}}
	const owner = "oldcluster/oldnodekey"
	oldVolume(t, f, s, "sfc-volume-old", owner)
	check := func(native, want string) adopt.Check {
		t.Helper()
		got := m.AdoptCheckManaged(ctx, native, want, bind, time.Unix(5, 0), priv, node)
		if err := adopt.Verify(got); err != nil {
			t.Fatalf("the check does not verify: %v", err)
		}
		return got
	}
	if got := check("sfc-volume-old", owner); got.Verdict != adopt.VerdictOK {
		t.Fatalf("a matching volume was refused: %+v", got)
	}
	if got := check("sfc-volume-old", "another/owner"); got.Verdict != adopt.VerdictRefused || !strings.HasPrefix(got.Reason, adopt.ReasonMismatch) {
		t.Fatalf("another owner was accepted: %+v", got)
	}
	if got := check("sfc-volume-none", owner); got.Verdict != adopt.VerdictRefused || !strings.HasPrefix(got.Reason, adopt.ReasonAbsent) {
		t.Fatalf("a missing volume was accepted: %+v", got)
	}
	v := f.volumes["sfc-volume-old"]
	v.Mountpoint = filepath.Join(t.TempDir(), "gone")
	f.volumes["sfc-volume-old"] = v
	if got := check("sfc-volume-old", owner); got.Verdict != adopt.VerdictRefused || !strings.HasPrefix(got.Reason, adopt.ReasonUnreadable) {
		t.Fatalf("a volume with no directory was accepted: %+v", got)
	}
	if f.createCount() != 0 || f.deleteCount() != 0 {
		t.Fatal("the check changed the engine")
	}
}
