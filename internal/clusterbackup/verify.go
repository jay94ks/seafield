// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"crypto/sha256"
	"io"

	"github.com/jay94ks/seafield/internal/cluster"
)

// Verify reads a whole backup file with key and checks everything it can
// without a running cluster: the file decrypts to its authenticated end, the
// voter's signature, the snapshot's binding, digest and strict decoding, and
// the digests of the certificate and secret-items sections. It returns the
// manifest.
func Verify(r io.Reader, key Key) (Manifest, error) {
	c, snapshot, err := Open(r, key)
	if err != nil {
		return Manifest{}, err
	}
	defer clear(c.RecipientKey)
	m := c.Manifest
	if VerifySignature(m, c.Signature) != nil {
		return Manifest{}, ErrBackup
	}
	h := sha256.New()
	snap := io.LimitReader(snapshot, int64(m.SnapshotSize))
	point, _, err := cluster.ReadSnapshot(m.Cluster, io.TeeReader(snap, h))
	if err != nil {
		return Manifest{}, ErrBackup
	}
	if _, err := io.Copy(h, snap); err != nil {
		return Manifest{}, ErrBackup
	}
	// The certificate section follows; draining it reaches the authenticated
	// end, so trailing bytes or a cut file fail here.
	ch := sha256.New()
	n, err := io.CopyN(ch, snapshot, int64(m.CertificatesSize))
	if err != nil || uint64(n) != m.CertificatesSize {
		return Manifest{}, ErrBackup
	}
	// The secret-items section follows the certificates.
	sh := sha256.New()
	n, err = io.Copy(sh, snapshot)
	if err != nil || uint64(n) != m.SecretsSize {
		return Manifest{}, ErrBackup
	}
	var digest, certs, secrets [32]byte
	copy(digest[:], h.Sum(nil))
	if m.CertificatesSize != 0 {
		copy(certs[:], ch.Sum(nil))
	}
	if m.SecretsSize != 0 {
		copy(secrets[:], sh.Sum(nil))
	}
	if certs != m.CertificatesDigest || secrets != m.SecretsDigest || digest != m.SnapshotDigest || point.RaftIndex != m.RaftIndex || point.Term != m.Term || point.Index != m.Index || point.StateDigest != m.StateDigest {
		return Manifest{}, ErrBackup
	}
	return m, nil
}

// Sections reads the snapshot, the certificate section and the secret-items
// section of an opened backup whole and checks the sizes and digests the manifest states. The
// certificate section is empty when the backup carries none.
func Sections(m Manifest, body io.Reader) (snapshot, certificates, secrets []byte, err error) {
	if m.SnapshotSize == 0 || m.SnapshotSize > 1<<40 || m.CertificatesSize > MaxCertificatesSize || m.SecretsSize > MaxSecretsSize {
		return nil, nil, nil, ErrBackup
	}
	snapshot = make([]byte, m.SnapshotSize)
	if _, err = io.ReadFull(body, snapshot); err != nil {
		return nil, nil, nil, ErrBackup
	}
	certificates = make([]byte, m.CertificatesSize)
	if _, err = io.ReadFull(body, certificates); err != nil {
		return nil, nil, nil, ErrBackup
	}
	secrets = make([]byte, m.SecretsSize)
	if _, err = io.ReadFull(body, secrets); err != nil {
		return nil, nil, nil, ErrBackup
	}
	// The authenticated end: nothing may follow.
	if n, err := io.Copy(io.Discard, body); err != nil || n != 0 {
		return nil, nil, nil, ErrBackup
	}
	if sha256.Sum256(snapshot) != m.SnapshotDigest || (m.CertificatesSize != 0 && sha256.Sum256(certificates) != m.CertificatesDigest) || (m.SecretsSize != 0 && sha256.Sum256(secrets) != m.SecretsDigest) {
		return nil, nil, nil, ErrBackup
	}
	return snapshot, certificates, secrets, nil
}
