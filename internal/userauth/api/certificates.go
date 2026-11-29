// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// CertificatesReply is the reply of the certificates method.
type CertificatesReply struct {
	Page         control.CertificatePage
	RootRevision uint64
}

var CertificatesMethod = Method[control.CertificateQuery, CertificatesReply]{Name: "certificates"}
