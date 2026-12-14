// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"testing"
)

// The memo never vouches for different bytes: any change to a certificate
// that passed once is validated from scratch and refused.
func TestValidateMemoKeepsVerdictsForChangedCertificates(t *testing.T) {
	v, _, m := signedCertificate(t, 10, 300, 20, "memo.example")
	defer m.Clear()
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := v.Validate(); err != nil {
		t.Fatal("memoized second call failed", err)
	}
	for name, mutate := range map[string]func(*Certificate){
		"signature": func(c *Certificate) { c.Signature = bytes.Clone(c.Signature); c.Signature[0] ^= 1 },
		"request":   func(c *Certificate) { c.Request += "x" },
		"chain":     func(c *Certificate) { c.Chain = append(bytes.Clone(c.Chain), '\n') },
		"uploader":  func(c *Certificate) { c.Metadata.UploadedBy += "x" },
	} {
		c := v
		mutate(&c)
		if c.Validate() == nil {
			t.Fatal("changed certificate accepted from the memo:", name)
		}
	}
}
