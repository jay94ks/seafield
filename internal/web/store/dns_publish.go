// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Domain records publication (docs/reference/web-api/71-domain-records.md):
// what the web last put at the domain's provider for the records sfcd keeps
// (control/dns-records). Record values that came from a provider never
// include its token.
var bucketDNSPublish = []byte("dns-publish")

// DNSPublish is one domain's publication state.
type DNSPublish struct {
	Domain   string    `json:"domain"`
	Tenant   string    `json:"tenant,omitempty"` // the domain's owner tenant, for /live
	Provider string    `json:"provider,omitempty"`
	State    string    `json:"state"` // in-sync, pending, failed, kept, no-provider
	SyncedAt time.Time `json:"syncedAt,omitzero"`
	// CheckedAt is the last time the provider was read and compared.
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	// Desired is the fingerprint of what the records asked for when last
	// published; a different one means publish again.
	Desired string `json:"desired,omitempty"`
	// Records by record ID: what was put at the provider.
	Records map[string]*DNSPublishedRecord `json:"records,omitempty"`
}

// DNSPublishedRecord is one record's RRSet as last put.
type DNSPublishedRecord struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	TTL      int      `json:"ttl"`
	Values   []string `json:"values"`
	State    string   `json:"state"`
	Warnings []string `json:"warnings,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// GetDNSPublish loads a domain's publication (ErrNotFound before the first).
func (s *Store) GetDNSPublish(domain string) (*DNSPublish, error) {
	var p DNSPublish
	err := s.db.View(func(tx *bolt.Tx) error { return getJSON(tx.Bucket(bucketDNSPublish), []byte(domain), &p) })
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// PutDNSPublish replaces a domain's publication.
func (s *Store) PutDNSPublish(p *DNSPublish) error {
	err := s.db.Update(func(tx *bolt.Tx) error { return putJSON(tx.Bucket(bucketDNSPublish), []byte(p.Domain), p) })
	s.changed(err, Change{Kind: "dns-records", Tenant: p.Tenant, ID: p.Domain})
	return err
}

// DeleteDNSPublish forgets a domain's publication.
func (s *Store) DeleteDNSPublish(domain string) error {
	err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucketDNSPublish).Delete([]byte(domain)) })
	s.changed(err, Change{Kind: "dns-records", ID: domain, Deleted: true})
	return err
}

// ListDNSPublish loads every domain's publication.
func (s *Store) ListDNSPublish() ([]*DNSPublish, error) {
	var out []*DNSPublish
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketDNSPublish).ForEach(func(k, v []byte) error {
			var p DNSPublish
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			out = append(out, &p)
			return nil
		})
	})
	return out, err
}
