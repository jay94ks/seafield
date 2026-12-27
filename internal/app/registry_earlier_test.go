// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"testing"
)

func TestRegistryOtherLife(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if registryOtherLife(root, "registry-5") {
		t.Fatal("an empty volume holds an earlier registry")
	}
	if err = root.Mkdir("registry-5", 0700); err != nil {
		t.Fatal(err)
	}
	if registryOtherLife(root, "registry-5") {
		t.Fatal("its own directory counts as an earlier one")
	}
	if err = root.Mkdir("registry", 0700); err != nil {
		t.Fatal(err)
	}
	if !registryOtherLife(root, "registry-5") {
		t.Fatal("an earlier directory is not seen")
	}
}
