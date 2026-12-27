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
	section, err := certstore.EncodeBackupBodies(r.controlPolicy.Cluster, bodies)
	if err != nil {
		return nil, 0, err
	}
	if missing > 0 {
		logsub.Warnf(logsub.Engine, "cluster backup: this voter holds no body for %d of %d certificate records; they are not in the backup", missing, len(book.Records))
	}
	return section, missing, nil
}

// restoreCertificateBodies puts the backup's sealed bodies back into this
// server's live store, which is the new cluster's only voter and leader. The
// signers are the backed-up cluster's own nodes (all lost); a body the restored
// records do not name is refused. The data keys of the certificates come back
// as secret items (restoreSecretItems), each opened by the recipient key the
// backup file kept.
func (r *Runtime) restoreCertificateBodies(b *RestoreBackup) error {
	if len(b.bodies) == 0 {
		return nil
	}
	_, _, err := r.putBackBodies(b.policy(), b.state, b.Manifest.Members, b.bodies)
	return err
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
