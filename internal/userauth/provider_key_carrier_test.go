// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestProviderKeyRequestCarrierRules(t *testing.T) {
	carrier := &ProviderKeyCarrier{PublicKey: [32]byte{1}, At: 10, Signature: make([]byte, 64)}
	for name, c := range map[string]struct {
		q  ProviderKeyRequest
		ok bool
	}{
		"own loan":                    {ProviderKeyRequest{Account: "hs", Feature: control.ProviderDNS, Purpose: "dns-read"}, true},
		"own loan through a tenant":   {ProviderKeyRequest{Account: "hs", Feature: control.ProviderDNS, Purpose: "dns-read", Tenant: "shop"}, false},
		"carried":                     {ProviderKeyRequest{Account: "hs", Feature: control.ProviderACME, Purpose: "acme-order", Carrier: carrier}, true},
		"carried through a tenant":    {ProviderKeyRequest{Account: "hs", Feature: control.ProviderDNS, Purpose: "dns-change", Tenant: "shop", Carrier: carrier}, true},
		"ACME through a tenant":       {ProviderKeyRequest{Account: "hs", Feature: control.ProviderACME, Purpose: "acme-order", Tenant: "shop", Carrier: carrier}, false},
		"carrier without a signature": {ProviderKeyRequest{Account: "hs", Feature: control.ProviderDNS, Purpose: "dns-read", Carrier: &ProviderKeyCarrier{PublicKey: [32]byte{1}, At: 10}}, false},
	} {
		if c.q.Valid() != c.ok {
			t.Error(name, !c.ok)
		}
	}
	// the signed message names the session and every request field
	s := access.Session{ID: "s1", User: "u", Credential: "c"}
	q := ProviderKeyRequest{Account: "hs", Feature: control.ProviderDNS, Purpose: "dns-read", Tenant: "shop"}
	base := ProviderKeyCarrierMessage([32]byte{9}, s, q, 10)
	other := s
	other.ID = "s2"
	moved := q
	moved.Purpose = "dns-change"
	for _, m := range [][]byte{ProviderKeyCarrierMessage([32]byte{8}, s, q, 10), ProviderKeyCarrierMessage([32]byte{9}, other, q, 10), ProviderKeyCarrierMessage([32]byte{9}, s, moved, 10), ProviderKeyCarrierMessage([32]byte{9}, s, q, 11)} {
		if bytes.Equal(m, base) {
			t.Fatal("message does not bind", string(m))
		}
	}
}
