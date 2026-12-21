// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/certstore"
)

func entry(id byte, hosts ...string) certstore.Entry {
	return certstore.Entry{Certificate: certstore.Certificate{
		Metadata:  certstore.Metadata{ID: certstore.ID{id}, Hosts: hosts},
		Chain:     []byte("-----BEGIN CERTIFICATE-----\nPUBLIC\n-----END CERTIFICATE-----\n"),
		SealedKey: []byte("sealed-under-the-old-master"),
	}}
}

func TestCertificatesCarryNoKeyAndAreMarkedForSealing(t *testing.T) {
	disabled := entry(1, "old.example.com")
	disabled.DisabledAt, disabled.DisabledBy = 5, "admin"
	recs, err := Certificates(certstore.Catalog{Certificates: []certstore.Entry{entry(2, "shop.example.com", "*.shop.example.com"), disabled}})
	if err != nil || len(recs) != 2 {
		t.Fatal(err, len(recs))
	}
	if recs[0].OldID != (certstore.ID{1}).String() || recs[1].OldID != (certstore.ID{2}).String() {
		t.Fatal("not ordered by ID", recs[0].OldID)
	}
	for _, r := range recs {
		if !r.HasSecret || r.OldRevision != CertificateRevision {
			t.Fatal("a certificate must be sealed with the fixed revision", r)
		}
		if strings.Contains(string(r.Data), "sealed-under-the-old-master") || strings.Contains(string(r.Data), "SealedKey") {
			t.Fatal("the key material is in Data", string(r.Data))
		}
	}
	var d CertificateData
	if err := json.Unmarshal(recs[0].Data, &d); err != nil || !d.Disabled || d.DisabledBy != "admin" || d.Source != "upload" || !strings.Contains(d.Chain, "BEGIN CERTIFICATE") {
		t.Fatal("disabled certificate lost its state", err, d)
	}
}

func TestCertificatesRefuseOneWithoutChainOrKey(t *testing.T) {
	e := entry(3, "x.example.com")
	e.Certificate.SealedKey = nil
	if _, err := Certificates(certstore.Catalog{Certificates: []certstore.Entry{e}}); err == nil {
		t.Fatal("a certificate without a key was exported")
	}
}
