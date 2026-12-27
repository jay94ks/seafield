// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
)

// SealRequest is the proof of possession that comes with the data key of a
// new certificate upload. Proof is a signature by the certificate's own
// private key over SealRequestBytes, so only a node that holds that private
// key can put a key under the certificate's ID.
type SealRequest struct {
	Schema          uint8
	Cluster, Member [32]byte
	ID              ID
	Leaf            []byte
	At              int64
	Proof           []byte
}

func SealRequestBytes(q SealRequest) []byte {
	q.Proof = nil
	raw, _ := json.Marshal(q)
	digest := sha256.Sum256(append([]byte("sfc-certificate-seal-1\x00"), raw...))
	return digest[:]
}

// SignSealRequest signs q with the certificate private key.
func SignSealRequest(q SealRequest, key crypto.Signer) (SealRequest, error) {
	digest := SealRequestBytes(q)
	var err error
	if _, ok := key.Public().(*rsa.PublicKey); ok {
		q.Proof, err = key.Sign(rand.Reader, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256})
	} else {
		q.Proof, err = key.Sign(rand.Reader, digest, crypto.SHA256)
	}
	if err != nil {
		return SealRequest{}, ErrCertificate
	}
	return q, nil
}

// Verify checks the leaf, its ID and the possession proof. Freshness and
// the requester's membership are the caller's checks.
func (q SealRequest) Verify(cluster [32]byte) error {
	if q.Schema != 1 || q.Cluster != cluster || q.Member == ([32]byte{}) || sha256.Sum256(q.Leaf) != q.ID || len(q.Proof) == 0 || len(q.Proof) > 1024 {
		return ErrCertificate
	}
	leaf, err := x509.ParseCertificate(q.Leaf)
	if err != nil {
		return ErrCertificate
	}
	digest := SealRequestBytes(q)
	switch pub := leaf.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(pub, digest, q.Proof) {
			return ErrCertificate
		}
	case *rsa.PublicKey:
		if rsa.VerifyPSS(pub, crypto.SHA256, digest, q.Proof, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) != nil {
			return ErrCertificate
		}
	default:
		return ErrCertificate
	}
	return nil
}
