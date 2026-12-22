// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/logsub"
)

// backupCertificates is the certificate section of a cluster backup: the
// sealed bodies this voter holds for the records of the backed-up state.
// Nothing is unsealed; a record whose body is not held here is counted.
func (r *Runtime) backupCertificates(s state.State) ([]byte, int, error) {
	book, err := r.controlPolicy.CertRecords(s)
	if err != nil {
		return nil, 0, err
	}
	bodies, missing, err := r.certLive().Backup(book.Records)
	if err != nil {
		return nil, 0, err
	}
	keys := r.backupCertificateKeys(bodies)
	section, err := certstore.EncodeBackup(r.controlPolicy.Cluster, bodies, keys)
	if err != nil {
		return nil, 0, err
	}
	if missing > 0 {
		logsub.Warnf(logsub.Engine, "cluster backup: this voter holds no body for %d of %d certificate records; they are not in the backup", missing, len(book.Records))
	}
	return section, missing, nil
}

// backupCertificateKeys seals the data key of each body this voter holds a box
// for under the master key the backup carries anyway, so a restore gets the keys
// back. It is the interim until the backup is sealed to the admin key instead of
// a master (devel next-version/per-node-sealing.md, step 5). A key this voter
// does not hold is left out and the restore leaves that certificate without it.
func (r *Runtime) backupCertificateKeys(bodies []certstore.CertBody) []certstore.BackupKey {
	master, err := r.certificateMaster()
	if err != nil {
		logsub.Warnf(logsub.Engine, "cluster backup: this voter has no master key, so no certificate key is in the backup")
		return nil
	}
	defer clear(master)
	node, err := r.certKeyOwnNode()
	if err != nil {
		return nil
	}
	var out []certstore.BackupKey
	for _, b := range bodies {
		id := b.Certificate.Metadata.ID
		key, err := node.Open(certKeyItem(id))
		if err != nil {
			continue
		}
		sealed, err := certstore.SealBackupKey(master, id, key)
		clear(key)
		if err == nil {
			out = append(out, certstore.BackupKey{ID: id, Sealed: sealed})
		}
	}
	if len(out) < len(bodies) {
		logsub.Warnf(logsub.Engine, "cluster backup: this voter holds the key of %d of %d certificates; the others are not restorable from it", len(out), len(bodies))
	}
	return out
}

// restoreCertificateBodies puts the backup's sealed bodies back into this
// server's live store, which is the new cluster's only voter and leader. The
// signers are the backed-up cluster's own nodes (all lost): once this server
// holds the master key it signs the bodies anew like any body whose signer
// is no longer trusted. A body the restored records do not name is refused.
func (r *Runtime) restoreCertificateBodies(b *RestoreBackup) error {
	if len(b.bodies) == 0 {
		return nil
	}
	if _, _, err := r.putBackBodies(b.policy(), b.state, b.Manifest.Members, b.bodies); err != nil {
		return err
	}
	return r.restoreCertificateKeys(b)
}

// restoreCertificateKeys opens each backed-up data key with the backup's master
// key, checks it against the certificate it belongs to, and keeps it as this
// server's own box.
func (r *Runtime) restoreCertificateKeys(b *RestoreBackup) error {
	node, err := r.certKeyOwnNode()
	if err != nil {
		return err
	}
	byID := map[certstore.ID]certstore.Certificate{}
	for _, body := range b.bodies {
		byID[body.Certificate.Metadata.ID] = body.Certificate
	}
	kept := 0
	for _, k := range b.keys {
		c, ok := byID[k.ID]
		if !ok {
			continue
		}
		key, err := certstore.OpenBackupKey(b.master, k.ID, k.Sealed)
		if err != nil {
			logsub.Warnf(logsub.Engine, "restore: the key of certificate %x did not open", k.ID[:4])
			continue
		}
		if certKeyVerify(c.KeyID)(key) != nil {
			clear(key)
			logsub.Warnf(logsub.Engine, "restore: the key of certificate %x is not the one the certificate names", k.ID[:4])
			continue
		}
		err = node.Put(certKeyItem(k.ID), key)
		clear(key)
		if err != nil {
			return err
		}
		kept++
	}
	logsub.Infof(logsub.Engine, "restore: %d certificate keys put back as this server's own boxes", kept)
	return nil
}

// putBackBodies puts bodies into the live store for the records of s; the
// signers allowed are members' keys. It returns how many were kept and each
// refusal with its reason.
func (r *Runtime) putBackBodies(policy control.Policy, s state.State, members []clusterbackup.Member, bodies []certstore.CertBody) (kept int, refused []certstore.BodyRefusal, err error) {
	book, err := policy.CertRecords(s)
	if err != nil {
		return 0, nil, fmt.Errorf("backup certificate records: %w", err)
	}
	signers := map[[32]byte]bool{}
	for _, m := range members {
		signers[m.Key] = true
	}
	kept, refused = r.certLive().Restore(book.Records, bodies, func(k [32]byte) bool { return signers[k] })
	// A backup holds at most MaxEntries bodies and a restore runs once, so
	// every refusal gets its own line: which certificate and why.
	for _, no := range refused {
		logsub.Warnf(logsub.Engine, "restore: certificate %s from the backup was not taken: %s", no.ID, no.Reason)
	}
	logsub.Infof(logsub.Engine, "restore: %d certificate bodies put back into the live store", kept)
	return kept, refused, nil
}
