// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// CertificateRevision is the OldRevision of every certificate record, and what
// the sealing side reports for it. A certificate is content-addressed (its ID
// is the SHA-256 of the leaf) and never changes: a renewal is a new
// certificate with a new ID, so there is no revision to move, and one that
// disappeared between the snapshot and the seal call fails the seal instead.
const CertificateRevision = 1

// CertificateData is a certificate as the new cluster's create-cert-record
// takes it (section 10.1): the public facts and the chain. The private key is
// not here; it travels sealed.
type CertificateData struct {
	Names  []string
	Source string
	Chain  string
	// Disabled certificates are exported as they are: the new cluster keeps
	// them out of service.
	Disabled   bool   `json:",omitempty"`
	DisabledBy string `json:",omitempty"`
}

// Certificates returns one record per certificate of the old store, ordered by
// ID. Every record has a secret: the sealed key, which the old cluster opens
// and seals to the new one (exportbundle.Sealer).
func Certificates(c certstore.Catalog) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, e := range c.Certificates {
		v := e.Certificate
		if len(v.Chain) == 0 || len(v.SealedKey) == 0 {
			return nil, fmt.Errorf("exportsource: certificate %s has no chain or no key", v.Metadata.ID)
		}
		raw, err := json.Marshal(CertificateData{Names: v.Metadata.Hosts, Source: "upload", Chain: string(v.Chain), Disabled: e.Disabled(), DisabledBy: e.DisabledBy})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: v.Metadata.ID.String(), OldRevision: CertificateRevision, Data: raw, HasSecret: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
