// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

// bucketDeployRollouts indexes the deploy ops whose begin-app sfcd took
// but whose app operation has not settled yet (the watcher reads the app
// and settles them; qa4: "배포 완료" was told while the app stayed
// Applying).
var bucketDeployRollouts = []byte("deploy-rollouts")

// DeployRollout is a deploy job's app operation as last read.
type DeployRollout struct {
	// State: applying (not settled), succeeded, failed, superseded (a
	// later operation took the app), gone (the app left) or unknown (no
	// answer for a week).
	State string `json:"state"`
	// Status is sfcd's operation status as last read (Applying,
	// Verifying, Succeeded, Failed, ...).
	Status    string    `json:"status,omitempty"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
}

// PendingRollout is one index row: the op (by user and ID) and the app.
type PendingRollout struct {
	User   string    `json:"user"`
	Op     string    `json:"op"`
	Tenant string    `json:"tenant"`
	App    string    `json:"app"`
	Upload string    `json:"upload"`
	Since  time.Time `json:"since"`
}

func rolloutKey(user, op string) []byte { return []byte(user + "\x00" + op) }

func (s *Store) PutPendingRollout(p *PendingRollout) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketDeployRollouts), rolloutKey(p.User, p.Op), p)
	})
}

func (s *Store) DeletePendingRollout(user, op string) error {
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketDeployRollouts).Delete(rolloutKey(user, op)) })
}

func (s *Store) ListPendingRollouts() ([]*PendingRollout, error) {
	var out []*PendingRollout
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketDeployRollouts).ForEach(func(k, v []byte) error {
			var p PendingRollout
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			out = append(out, &p)
			return nil
		})
	})
	return out, err
}
