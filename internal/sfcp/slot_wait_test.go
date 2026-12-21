// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
)

// A volume transfer reopened at once after a failed attempt waits for the old
// attempt's slot instead of being refused as an overload; a slot that stays
// taken still refuses it after slotWait, and a purpose without slotWait
// refuses at once.
func TestAFollowingTransferWaitsForTheSlotOfTheAttemptBeforeIt(t *testing.T) {
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewTransport(self, [32]byte{1}, func(Identity) (Peer, bool) { return Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	key := Identity{9}
	old, ok := tr.acquire(key, VolumeTransfer)
	if !ok {
		t.Fatal("no first slot")
	}
	if _, ok = tr.acquire(key, VolumeTransfer); ok {
		t.Fatal("the volume purpose has more than one slot")
	}
	time.AfterFunc(60*time.Millisecond, old) // the old handler unwinds
	start := time.Now()
	release, ok := tr.acquireWithin(context.Background(), key, VolumeTransfer)
	if !ok {
		t.Fatal("the following transfer was refused while the old attempt unwound")
	}
	if time.Since(start) > volumeSlotWait/2 {
		t.Fatal("it waited for the whole bound")
	}
	// The slot stays taken: refused after the bound (a short bound for the test).
	saved := purposes[VolumeTransfer]
	short := saved
	short.slotWait = 80 * time.Millisecond
	purposes[VolumeTransfer] = short
	t.Cleanup(func() { purposes[VolumeTransfer] = saved })
	start = time.Now()
	if _, ok = tr.acquireWithin(context.Background(), key, VolumeTransfer); ok || time.Since(start) < 70*time.Millisecond {
		t.Fatalf("a slot that stays taken was handed out (ok=%v after %s)", ok, time.Since(start))
	}
	release()
	// A purpose without slotWait refuses at once.
	hold, ok := tr.acquire(key, ClusterBackup)
	if !ok {
		t.Fatal("no slot")
	}
	defer hold()
	if _, ok = tr.acquire(key, ClusterBackup); ok {
		t.Fatal("limit not 1")
	}
	start = time.Now()
	if _, ok = tr.acquireWithin(context.Background(), key, ClusterBackup); ok || time.Since(start) > 50*time.Millisecond {
		t.Fatal("a purpose without slotWait waited")
	}
}
