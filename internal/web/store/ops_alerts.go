// SPDX-License-Identifier: Apache-2.0

package store

import (
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bucketOpsAlerts    = []byte("ops-alerts")
	bucketOpsAlertMeta = []byte("ops-alert-meta")
	keyOpsAlertMeta    = []byte("meta")
)

// OpsAlert is one operations alert (devel/design/ops-alerts.md): opened
// by an sfcd event, or by the web itself (alerts-blind), and resolved
// once. Key is the kind and its target; while it is open, the same event
// is not told again. Incident points at an incident the incident response
// opened for the same event; alerts make no incident of their own.
type OpsAlert struct {
	Key   string `json:"key"`
	Kind  string `json:"kind"`  // node-down, quorum-degraded, disk-low, memory-low, alerts-blind
	Scope string `json:"scope"` // cluster, tenant, app
	Node  string `json:"node,omitempty"`
	FS    string `json:"fs,omitempty"` // disk-low: the filesystem
	// Mount: disk-low, where the filesystem is mounted, with the storage
	// roots on it (what the title shows; FS is a long ID).
	Mount  string `json:"mount,omitempty"`
	PairID string `json:"pairId,omitempty"`
	// Certificate alerts: the route's tenant and app ("" = a tenant
	// route), host, route, and days left.
	Tenant string `json:"tenant,omitempty"`
	App    string `json:"app,omitempty"`
	Host   string `json:"host,omitempty"`
	Route  string `json:"route,omitempty"`
	Days   int    `json:"days,omitempty"`
	Detail string `json:"detail,omitempty"`
	// start-gave-up: the container ("service/instance") and its exit code.
	Task     string `json:"task,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	// start-waiting: others wait for this service (Task is its name).
	Blocking bool `json:"blocking,omitempty"`
	// Apps: node-down, the apps each tenant had on the node when it was
	// told (tenant → apps), so the recovery reaches the same people.
	Apps       map[string][]string `json:"apps,omitempty"`
	Incident   string              `json:"incident,omitempty"`
	OpenedAt   time.Time           `json:"openedAt"`
	NotifiedAt time.Time           `json:"notifiedAt"`
	LastAt     time.Time           `json:"lastAt"` // the last event of it (quorum: quiet since)
	ResolvedAt time.Time           `json:"resolvedAt,omitzero"`
}

// Open: not resolved yet.
func (a *OpsAlert) Open() bool { return a.ResolvedAt.IsZero() }

// OpsAlertMeta is what alerts need between rounds: when the watcher
// stopped running (alerts-blind counts from it), and the system
// administrators last read from sfcd, who are told when sfcd cannot be
// asked.
type OpsAlertMeta struct {
	NotRunningSince time.Time `json:"notRunningSince,omitzero"`
	Admins          []string  `json:"admins,omitempty"`
}

// GetOpsAlert returns the alert with key (ErrNotFound when none).
func (s *Store) GetOpsAlert(key string) (*OpsAlert, error) {
	a := &OpsAlert{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket(bucketOpsAlerts), []byte(key), a)
	})
	return a, err
}

// PutOpsAlert stores or replaces an alert.
func (s *Store) PutOpsAlert(a *OpsAlert) (err error) {
	defer func() { s.changed(err, Change{Kind: "ops-alert", ID: a.Key}) }()
	return s.update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketOpsAlerts), []byte(a.Key), a)
	})
}

// ListOpsAlerts returns every kept alert, open and resolved.
func (s *Store) ListOpsAlerts() ([]*OpsAlert, error) {
	out := []*OpsAlert{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOpsAlerts).ForEach(func(_, v []byte) error {
			a := &OpsAlert{}
			if err := jsonUnmarshal(v, a); err != nil {
				return err
			}
			out = append(out, a)
			return nil
		})
	})
	return out, err
}

// PruneOpsAlerts deletes alerts resolved before cutoff.
func (s *Store) PruneOpsAlerts(cutoff time.Time) (int, error) {
	n := 0
	err := s.update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketOpsAlerts)
		var dead [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			a := &OpsAlert{}
			if err := jsonUnmarshal(v, a); err != nil {
				return err
			}
			if !a.Open() && a.ResolvedAt.Before(cutoff) {
				dead = append(dead, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range dead {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		n = len(dead)
		return nil
	})
	return n, err
}

// GetOpsAlertMeta returns the alert state between rounds (empty when none).
func (s *Store) GetOpsAlertMeta() (*OpsAlertMeta, error) {
	m := &OpsAlertMeta{}
	err := s.db.View(func(tx *bolt.Tx) error {
		err := getJSON(tx.Bucket(bucketOpsAlertMeta), keyOpsAlertMeta, m)
		if err == ErrNotFound {
			return nil
		}
		return err
	})
	return m, err
}

// PutOpsAlertMeta stores the alert state between rounds.
func (s *Store) PutOpsAlertMeta(m *OpsAlertMeta) error {
	return s.update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketOpsAlertMeta), keyOpsAlertMeta, m)
	})
}
