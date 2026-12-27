// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func validAdoptCertificate(q api.AdoptCertificateQuery) bool {
	a := q.Adoption
	return q.Request != "" && len(q.Request) <= 256 && a.Kind == "certs" && a.OldID != "" && len(a.OldID) <= 256 && a.BundleID != "" && len(a.BundleID) <= 128 && len(a.Data) > 0 && len(a.Data) <= exportbundle.MaxAdoptData["certs"] && validBoxes(a.ImportCluster, a.ImportEpoch, a.Boxes)
}

var _ = define(api.AdoptCertificateMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.AdoptCertificateQuery) (api.AdoptCertificateReply, string) {
	if !s.manageCluster(view, session) {
		logsub.Changed(logsub.Vault, "adopt-certificate/denied", "adopt-certificate refused: the session may not manage the cluster")
		return api.AdoptCertificateReply{}, "denied"
	}
	if !validAdoptCertificate(q) {
		logsub.Changed(logsub.Vault, "adopt-certificate/invalid", "adopt-certificate refused: the request is malformed")
		return api.AdoptCertificateReply{}, "invalid"
	}
	if s.CertificateAdopter == nil {
		logsub.Changed(logsub.Vault, "adopt-certificate/unavailable", "adopt-certificate refused: this server cannot adopt certificates (it is not a voter)")
		return api.AdoptCertificateReply{}, "unavailable"
	}
	for _, key := range []string{"denied", "invalid", "unavailable"} {
		logsub.ClearChanged(logsub.Vault, "adopt-certificate/"+key)
	}
	return s.CertificateAdopter(ctx, view, session, q)
})

// AdoptCertificate asks the leader to open one exported certificate and
// prepare its record.
func (c Client) AdoptCertificate(ctx context.Context, peer sfcp.Peer, session access.Session, q api.AdoptCertificateQuery) (api.AdoptCertificateReply, error) {
	return call(ctx, c, peer, session, api.AdoptCertificateMethod, q)
}
