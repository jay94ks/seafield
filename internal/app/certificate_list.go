// SPDX-License-Identifier: Apache-2.0

package app

import "github.com/jay94ks/seafield/internal/certstore"

// certificateBodyOf is the body this node holds of a record, for the list. A
// record whose body is absent or is not the record's is listed from the
// record alone; the list shows facts, it does not serve, so a body is not
// judged here.
func (r *Runtime) certificateBodyOf(rec certstore.CertRecord) (certstore.CertBody, bool) {
	if r.reports == nil {
		return certstore.CertBody{}, false
	}
	b, err := r.certLive().Get(rec.ID)
	if err != nil || b.ID != rec.ID {
		return certstore.CertBody{}, false
	}
	return b, true
}
