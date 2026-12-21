// SPDX-License-Identifier: Apache-2.0

package sfc

// Certificate store actions (docs/reference/certificate-store.md).
// create-cert-record takes control.CertRecordPut (control.NewCertRecordPut(receipt, source)); destroy-cert-record and
// disable-cert-record take control.CertRecordSelection{ID}. Expected is 0:
// a record is keyed by its 64-bit id. See fake_certificates_real.go.
const (
	ActionCreateCertRecord  = "create-cert-record"
	ActionDestroyCertRecord = "destroy-cert-record"
	ActionDisableCertRecord = "disable-cert-record"
	// ActionSetACMEResponder takes control.ACMEResponderChange; Expected is
	// the store revision.
	ActionSetACMEResponder = "set-acme-responder"
)
