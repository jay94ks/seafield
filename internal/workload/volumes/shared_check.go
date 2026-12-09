// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
)

// SharedCheck is the cold-export check of registry Volumes (cluster images
// step 3c, devel/design/cluster-images.md): it reads the Volume's data root
// without writing and fails while the registry's data still refers to blobs
// in the server's shared image store, so a copy of the Volume alone would be
// incomplete. sfcd installs it at start; this package does not know the
// registry format.
type SharedCheck func(Scope, *os.Root) error

// ErrSharedBlobs refuses a cold export of a registry Volume whose shared
// blobs are not filled back, or when no check is installed (fail closed).
var ErrSharedBlobs = errors.New("registry-shared-blobs")

var sharedCheck atomic.Pointer[SharedCheck]

// SetSharedCheck installs the check (sfcd at start).
func SetSharedCheck(f SharedCheck) {
	if f == nil {
		sharedCheck.Store(nil)
		return
	}
	sharedCheck.Store(&f)
}

// CheckSharedRoot runs the check for a registry Volume on an open cold
// root; other scopes pass. ExportCold calls it itself; WithCold serves
// clearing and restoring too, so its export caller (archive packing) calls
// this on the root it gets.
func CheckSharedRoot(s Scope, root *os.Root) error { return checkShared(s, root) }

func checkShared(s Scope, root *os.Root) error {
	if !s.RegistryManaged() {
		return nil
	}
	f := sharedCheck.Load()
	if f == nil || root == nil {
		return ErrSharedBlobs
	}
	if err := (*f)(s, root); err != nil {
		return errors.Join(ErrSharedBlobs, err)
	}
	return nil
}

// CheckShared runs the check on ready's cold data without exporting, so a
// caller can refuse before it records any copy work (backup). It takes the
// same declaration guard and read-only cold root as ExportCold.
func (m *NativeManager) CheckShared(ctx context.Context, ready NativeReady, c Consumer, o ArchiveOptions) error {
	if !ready.Spec.Scope.RegistryManaged() {
		return nil
	}
	guard := m.declaration(NativeKey(ready.Spec))
	guard.Lock()
	defer guard.Unlock()
	root, err := m.coldRoot(ctx, ready, c, o, false, false)
	if err != nil {
		return err
	}
	defer root.Close()
	return checkShared(ready.Spec.Scope, root)
}
