// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// AdoptCertificateQuery carries one "certs" item of an export: the public
// chain and names in Adoption.Data and the private key in the box sealed to the
// cluster's import key. Request is the request id of the signed
// create-cert-record change the importer will submit with the answer: the
// record carries it, so the body prepared here is tied to that change.
type AdoptCertificateQuery struct {
	Adoption exportbundle.Adoption
	Request  string
}

// AdoptCertificateReply is the record to commit. The leader has opened the
// box, checked the chain, and prepared the first body; nothing is in Raft yet.
// Creator is the calling user.
type AdoptCertificateReply struct {
	Record certstore.CertRecord
}

var AdoptCertificateMethod = Method[AdoptCertificateQuery, AdoptCertificateReply]{Name: "adopt-certificate"}
