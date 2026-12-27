// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/config"
)

const maxManifest = 64 << 10

// MaxCertificatesSize bounds the certificate section of a backup.
const MaxCertificatesSize = 16 << 20

// MaxSecretsSize bounds the secret-items section of a backup.
const MaxSecretsSize = 32 << 20

// SecretsMissing counts the items of one kind that no holder could give to the
// backup. A backup is made anyway; the count tells the administrator before a
// restore finds out.
type SecretsMissing struct {
	Kind  string
	Count uint32
}

// Member is one cluster member as the backed-up state lists it.
type Member struct {
	ID    string
	Key   [32]byte
	Voter bool
}

// Manifest describes one backup. The voter that made it signs it.
type Manifest struct {
	Schema    uint8
	Cluster   [32]byte
	Version   string // sfcd build that made it (major.minor.build)
	Operation string // the recorded cluster-backup operation
	User      string // the administrator who asked
	CreatedAt int64  // Unix seconds, the voter's clock

	RaftIndex, Term, Index uint64 // where the snapshot stands
	SnapshotSize           uint64
	SnapshotDigest         [32]byte // SHA-256 of the whole MDS1 snapshot
	StateDigest            [32]byte // the MDS1 header's state digest

	// Certificates is the sealed live certificate bodies the voter held
	// when it made the backup, written after the snapshot: its size (0 when
	// there are none) and SHA-256. The keys of the certificates are
	// separate secret items sealed to the recipient; the backup holds none unsealed.
	CertificatesSize   uint64
	CertificatesDigest [32]byte
	// CertificatesMissing counts the certificate records whose body the voter
	// did not hold (a body lives on the leader, voters and gateway nodes):
	// those are not in this backup.
	CertificatesMissing uint32

	// Secrets is the section of secret items (certificate keys, vault values,
	// ...), each sealed to the backup's one-time recipient by the node that
	// holds it, written after the certificate section: its size (0 when there
	// are none) and SHA-256. SecretsMissing names the items nobody gave.
	SecretsSize    uint64
	SecretsDigest  [32]byte
	SecretsMissing []SecretsMissing

	Members  []Member
	Voter    string   // member that made the backup
	VoterKey [32]byte // its identity key, which signs the manifest

	// The cluster's fixed policy, which `sfcd restore` needs to rebuild a
	// server from this file: the bootstrap administrator key, the trust root
	// that binds every stored record, and the original genesis server.
	Admin, TrustRoot [32]byte
	Genesis          config.Peer
}

// Valid checks the manifest's own shape.
func (m Manifest) Valid() bool {
	if m.Schema != 1 || m.Cluster == ([32]byte{}) || !text(m.Version, 64) || !text(m.Operation, 64) || !text(m.User, 128) || m.CreatedAt <= 0 || m.RaftIndex == 0 || m.Index == 0 || m.SnapshotSize == 0 || m.SnapshotDigest == ([32]byte{}) || m.StateDigest == ([32]byte{}) || (m.CertificatesSize == 0) != (m.CertificatesDigest == [32]byte{}) || m.CertificatesSize > MaxCertificatesSize || (m.SecretsSize == 0) != (m.SecretsDigest == [32]byte{}) || m.SecretsSize > MaxSecretsSize || !validMissing(m.SecretsMissing) || len(m.Members) == 0 || len(m.Members) > 512 || !text(m.Voter, 128) || m.VoterKey == ([32]byte{}) || m.Admin == ([32]byte{}) || m.TrustRoot == ([32]byte{}) || !text(m.Genesis.ID, 128) || !text(m.Genesis.Key, 128) || !text(m.Genesis.Endpoint, 255) || !m.Genesis.Voter {
		return false
	}
	seen := map[string]bool{}
	voter := false
	for _, e := range m.Members {
		if !text(e.ID, 128) || e.Key == ([32]byte{}) || seen[e.ID] {
			return false
		}
		seen[e.ID] = true
		if e.ID == m.Voter {
			voter = e.Voter && e.Key == m.VoterKey
		}
	}
	return voter
}

func validMissing(list []SecretsMissing) bool {
	if len(list) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, m := range list {
		if !text(m.Kind, 32) || m.Count == 0 || seen[m.Kind] {
			return false
		}
		seen[m.Kind] = true
	}
	return true
}

func text(s string, max int) bool { return s != "" && len(s) <= max && utf8.ValidString(s) }

func (m Manifest) encode() ([]byte, error) {
	if !m.Valid() {
		return nil, ErrBackup
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > maxManifest {
		return nil, ErrBackup
	}
	return raw, nil
}

func decodeManifest(raw []byte) (Manifest, error) {
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.More() || !m.Valid() {
		return Manifest{}, ErrBackup
	}
	if again, err := json.Marshal(m); err != nil || !bytes.Equal(again, raw) {
		return Manifest{}, ErrBackup
	}
	return m, nil
}

// SigningBytes is what the voter signs for m.
func SigningBytes(m Manifest) ([]byte, error) {
	raw, err := m.encode()
	if err != nil {
		return nil, err
	}
	return append([]byte("sfc-cluster-backup-manifest-1\x00"), raw...), nil
}

// Sign signs m with the voter's identity key.
func Sign(m Manifest, private ed25519.PrivateKey) ([]byte, error) {
	b, err := SigningBytes(m)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(private.Public().(ed25519.PublicKey), m.VoterKey[:]) {
		return nil, ErrBackup
	}
	return ed25519.Sign(private, b), nil
}

// VerifySignature checks the voter's signature on m.
func VerifySignature(m Manifest, signature []byte) error {
	b, err := SigningBytes(m)
	if err != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(m.VoterKey[:], b, signature) {
		return ErrBackup
	}
	return nil
}
