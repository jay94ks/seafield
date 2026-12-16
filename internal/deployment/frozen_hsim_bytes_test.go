// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// The hsim-compute document (apps/sfc-web testdata) must parse to the same
// bytes whatever storage features exist: app.yaml grammar is untouched by
// storage-disk-names and volume-register-paths (pinned digest of the parsed
// Compose; change it only when the document or its grammar is meant to change).
func TestFrozenHsimComposeParsesToTheSameBytes(t *testing.T) {
	raw, err := os.ReadFile("../../apps/sfc-web/web/src/lib/testdata/hsim-compute-app.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseCompose(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	const want = "8a7eb6d94cbadc949b25dc200e7692a7759dc4beab6034c163cb741bd3ce4fdc"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatal("parsed bytes changed:", got)
	}
}
