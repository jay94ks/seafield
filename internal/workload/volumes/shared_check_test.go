// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"errors"
	"os"
	"testing"
)

func TestSharedCheckFailsClosed(t *testing.T) {
	old := sharedCheck.Load()
	t.Cleanup(func() { sharedCheck.Store(old) })
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	registryScope := Scope{Cluster: [32]byte{1}, Tenant: "t", Registry: "r", ID: "data", Generation: 1}
	appScope := Scope{Cluster: [32]byte{1}, Tenant: "t", App: "a", ID: "data", Generation: 1}

	SetSharedCheck(nil)
	if err = CheckSharedRoot(registryScope, root); !errors.Is(err, ErrSharedBlobs) {
		t.Fatal("no check installed passed", err)
	}
	if err = CheckSharedRoot(appScope, root); err != nil {
		t.Fatal("app Volume checked", err)
	}
	called := 0
	SetSharedCheck(func(s Scope, r *os.Root) error {
		called++
		if s != registryScope || r != root {
			t.Fatal("wrong arguments")
		}
		return errors.New("markers left")
	})
	if err = CheckSharedRoot(registryScope, root); !errors.Is(err, ErrSharedBlobs) || called != 1 {
		t.Fatal("refusal", err, called)
	}
	SetSharedCheck(func(Scope, *os.Root) error { return nil })
	if err = CheckSharedRoot(registryScope, root); err != nil {
		t.Fatal(err)
	}
}
