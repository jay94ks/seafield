// SPDX-License-Identifier: Apache-2.0

// Package adopt is the node side of re-registering a resource from an old
// cluster into a new one: a node looks at what exists on it, read only, and
// answers with a signed Check. It creates nothing and writes nothing to Raft;
// the adopt command (cluster side) verifies the Check before it commits.
package adopt

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// Kinds of check.
const (
	KindVolumeManaged  = "volume-managed"
	KindVolumeFixed    = "volume-fixed"
	KindOldClusterStop = "old-cluster-stopped"
	KindCertificate    = "certificate"
	VerdictOK          = "ok"
	VerdictRefused     = "refused"
	ReasonAbsent       = "absent"
	ReasonMismatch     = "mismatch"
	ReasonRunning      = "running"
	ReasonUnreadable   = "unreadable"
	ReasonUnsupported  = "unsupported"
	// ReasonStandby: the node waits beside another cluster and looks at
	// nothing until standby is turned off.
	ReasonStandby      = "standby"
	schema             = 1
	maxSubject, maxWhy = 512, 512
	// maxPath bounds the subject of a fixed directory check, which is a path.
	maxPath = 4096
)

// Check is what a node found, signed by the node's key. Expect is what the
// bundle claims (a digest), Observed what the node saw (zero when nothing
// was there). OK means Observed equals a non-zero Expect.
type Check struct {
	Schema  int
	Kind    string
	Subject string
	// Cluster is the new cluster the check is for and ExportDigest the bundle
	// it is for: both are signed, so a check cannot be replayed into another
	// cluster or another bundle.
	Cluster      [32]byte
	ExportDigest [32]byte
	Node         [32]byte
	Expect       [32]byte
	Observed     [32]byte
	Verdict      string
	Reason       string `json:",omitempty"`
	// Sockets are the local sockets a stop proof asked about (sorted, no
	// duplicates), signed with the verdict so the proof says what it probed.
	// Other kinds have none.
	Sockets   []string `json:",omitempty"`
	At        int64
	Signature []byte `json:",omitempty"`
}

// Digest is what is signed: every field but the signature, length-prefixed.
func (c Check) Digest() [32]byte {
	h := sha256.New()
	str := func(s string) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	var at [8]byte
	binary.BigEndian.PutUint64(at[:], uint64(c.At))
	str("adopt-check")
	str(fmt.Sprint(c.Schema))
	str(c.Kind)
	str(c.Subject)
	h.Write(c.Cluster[:])
	h.Write(c.ExportDigest[:])
	h.Write(c.Node[:])
	h.Write(c.Expect[:])
	h.Write(c.Observed[:])
	str(c.Verdict)
	str(c.Reason)
	h.Write(at[:])
	if len(c.Sockets) > 0 { // only a stop proof has them: other digests keep their form
		str("sockets")
		for _, s := range c.Sockets {
			str(s)
		}
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Sign fills the verdict from Expect and Observed and signs the check.
func Sign(c Check, key ed25519.PrivateKey, node [32]byte) Check {
	c.Schema, c.Node = schema, node
	if c.Verdict == "" {
		switch {
		case c.Expect == [32]byte{}:
			c.Verdict, c.Reason = VerdictRefused, ReasonMismatch+": the bundle has no value to compare"
		case c.Observed == [32]byte{}:
			c.Verdict, c.Reason = VerdictRefused, ReasonAbsent
		case c.Observed != c.Expect:
			c.Verdict, c.Reason = VerdictRefused, ReasonMismatch
		default:
			c.Verdict = VerdictOK
		}
	}
	d := c.Digest()
	c.Signature = ed25519.Sign(key, d[:])
	return c
}

// Verify checks the shape and signature of a Check against the node it names,
// and that an ok check really has Observed equal to Expect. It does not say
// the node is a member: the adopt command checks that against Raft.
func Verify(c Check) error {
	switch {
	case c.Schema != schema:
		return errors.New("adopt check: unknown schema")
	case c.Kind != KindVolumeManaged && c.Kind != KindVolumeFixed && c.Kind != KindOldClusterStop && c.Kind != KindCertificate:
		return errors.New("adopt check: unknown kind")
	case len(c.Subject) == 0 || len(c.Subject) > maxSubject && (c.Kind != KindVolumeFixed || len(c.Subject) > maxPath) || len(c.Reason) > maxWhy:
		return errors.New("adopt check: subject or reason has no or too much text")
	case c.Verdict != VerdictOK && c.Verdict != VerdictRefused:
		return errors.New("adopt check: unknown verdict")
	case c.Verdict == VerdictOK && (c.Expect == [32]byte{} || c.Observed != c.Expect):
		return errors.New("adopt check: ok without a matching value")
	case c.Verdict == VerdictRefused && c.Reason == "":
		return errors.New("adopt check: a refusal says why")
	}
	d := c.Digest()
	if !ed25519.Verify(ed25519.PublicKey(c.Node[:]), d[:], c.Signature) {
		return errors.New("adopt check: signature does not verify")
	}
	return nil
}

// VolumeValue is the value a bundle expects of an app-managed volume: the
// engine volume's exact native name and the owner label it carries (the old
// cluster id and node key).
func VolumeValue(native, owner string) [32]byte {
	return sha256.Sum256([]byte("volume-managed\x00" + native + "\x00" + owner))
}

// FixedValue is the value a bundle expects of a fixed directory: the storage
// root (its ID and attested path) and the directory's path under it.
func FixedValue(root, rootPath, path string) [32]byte {
	return sha256.Sum256([]byte("volume-fixed\x00" + root + "\x00" + rootPath + "\x00" + path))
}
