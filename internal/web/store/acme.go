// SPDX-License-Identifier: Apache-2.0

package store

import (
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Certificate automation rows (devel/design/web-acme-plan.md). The ACME
// account is a provider account in sfcd (devel/design/provider-accounts.md)
// whose key the web borrows; certificate private keys go only to the
// cluster certificate store and never here. The public chain is
// public and kept for download and revocation.

// ACMECert is a certificate definition and its current public state.
type ACMECert struct {
	Name     string   `json:"name"` // the definition's own name (the store has no names)
	Names    []string `json:"names"`
	Account  string   `json:"account"` // the provider account (acme feature)
	KeyTypes []string `json:"keyTypes"`
	// Methods: the validation method an administrator chose for a name
	// ("dns-01" or "http-01"); a name not in it is chosen automatically.
	Methods     map[string]string `json:"methods,omitempty"`
	AutoRenew   bool              `json:"autoRenew"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	KeyType     string            `json:"keyType,omitempty"`
	Issuer      string            `json:"issuer,omitempty"`
	NotBefore   time.Time         `json:"notBefore,omitzero"`
	NotAfter    time.Time         `json:"notAfter,omitzero"`
	ChainPEM    string            `json:"-"` // public chain, served by its own endpoint
	NextRenew   time.Time         `json:"nextRenew,omitzero"`
	NextTry     time.Time         `json:"nextTry,omitzero"` // retry after a failed renewal
	// RenewBlocked: when the owner was told that renewal must be done by
	// hand (no delegated account, REQ-9). Once per renewal period.
	RenewBlocked time.Time `json:"renewBlocked,omitzero"`
	Failures     int       `json:"failures"`
	Warned       int       `json:"warned"` // last "days left" warning sent (14, 7, 3)
	LastOrder    string    `json:"lastOrder,omitempty"`
	OwnerID      string    `json:"ownerId"` // who gets renewal notifications
	CreatedBy    string    `json:"createdBy"`
	CreatedAt    time.Time `json:"createdAt"`
	// LostHandled: ids of the lost certificate keys (records of this
	// certificate's names) already issued again, newest last (at most 8): a
	// mark stays in the cluster until its record expires, and one mark
	// triggers one issue.
	LostHandled []string `json:"lostHandled,omitempty"`
	// AutoIssued: made by automatic issuance for an uncovered ingress host.
	AutoIssued *ACMEAutoIssued `json:"autoIssued,omitempty"`
}

// ACMEAutoIssued records which host made an automatic definition.
type ACMEAutoIssued struct {
	Host       string    `json:"host"`
	DetectedAt time.Time `json:"detectedAt"`
}

// ACMEStep is one step of an order.
type ACMEStep struct {
	Name   string    `json:"name"`
	State  string    `json:"state"` // done, failed, skipped
	At     time.Time `json:"at"`
	Detail string    `json:"detail,omitempty"`
}

// ACMEOrder is one issue or renewal run.
type ACMEOrder struct {
	ID        string     `json:"id"`
	Cert      string     `json:"cert"`
	At        time.Time  `json:"at"`
	By        string     `json:"by"` // username, or "자동 갱신"
	UserID    string     `json:"userId,omitempty"`
	Auto      bool       `json:"auto"`
	State     string     `json:"state"` // running, done, failed
	ErrorCode string     `json:"errorCode,omitempty"`
	Steps     []ACMEStep `json:"steps"`
	KeyType   string     `json:"keyType,omitempty"`
	// Names (sorted, lower case) and CA (the account's vendor ID) are what
	// the run asked for, kept for counting issuances after the definition
	// changes or goes.
	Names       []string `json:"names,omitempty"`
	CA          string   `json:"ca,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	OrphanTXT   []string `json:"orphanTxt,omitempty"` // TXT records left behind
	// StoreOp is the web op (acme-<order>) holding the signed put-certificate.
	StoreOp   string    `json:"storeOp,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func putRow(s *Store, b []byte, k []byte, v any) error {
	return s.db.Update(func(tx *bolt.Tx) error { return putJSON(tx.Bucket(b), k, v) })
}

func getRow(s *Store, b []byte, k []byte, v any) error {
	return s.db.View(func(tx *bolt.Tx) error { return getJSON(tx.Bucket(b), k, v) })
}

type acmeCertRow struct {
	ACMECert
	Chain string `json:"chainPem,omitempty"`
}

// CreateACMECert adds a definition; ErrConflict if the name exists.
func (s *Store) CreateACMECert(c *ACMECert) error {
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketACMECerts)
		if b.Get([]byte(c.Name)) != nil {
			return ErrConflict
		}
		return putJSON(b, []byte(c.Name), acmeCertRow{*c, c.ChainPEM})
	})
	s.changed(err, Change{Kind: "acme-cert", ID: c.Name})
	return err
}

// PutACMECert replaces a definition.
func (s *Store) PutACMECert(c *ACMECert) error {
	err := putRow(s, bucketACMECerts, []byte(c.Name), acmeCertRow{*c, c.ChainPEM})
	s.changed(err, Change{Kind: "acme-cert", ID: c.Name})
	return err
}

// GetACMECert loads a definition.
func (s *Store) GetACMECert(name string) (*ACMECert, error) {
	var r acmeCertRow
	if err := getRow(s, bucketACMECerts, []byte(name), &r); err != nil {
		return nil, err
	}
	r.ACMECert.ChainPEM = r.Chain
	return &r.ACMECert, nil
}

// ListACMECerts lists definitions.
func (s *Store) ListACMECerts() ([]*ACMECert, error) {
	var out []*ACMECert
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketACMECerts).ForEach(func(_, v []byte) error {
			var r acmeCertRow
			if err := jsonUnmarshal(v, &r); err != nil {
				return err
			}
			r.ACMECert.ChainPEM = r.Chain
			c := r.ACMECert
			out = append(out, &c)
			return nil
		})
	})
	return out, err
}

// DeleteACMECert removes a definition (its order history stays).
func (s *Store) DeleteACMECert(name string) error {
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketACMECerts)
		if b.Get([]byte(name)) == nil {
			return ErrNotFound
		}
		return b.Delete([]byte(name))
	})
	s.changed(err, Change{Kind: "acme-cert", ID: name, Deleted: true})
	return err
}

func acmeOrderKey(cert string, at time.Time, id string) []byte {
	return key(cert, fmt.Sprintf("%020d", at.UnixNano()), id)
}

// PutACMEOrder creates or replaces an order.
// An order belongs to its certificate: the change names the certificate.
func (s *Store) PutACMEOrder(o *ACMEOrder) error {
	err := putRow(s, bucketACMEOrders, acmeOrderKey(o.Cert, o.At, o.ID), o)
	s.changed(err, Change{Kind: "acme-cert", ID: o.Cert})
	return err
}

// ListACMEOrders lists a certificate's orders, newest first.
func (s *Store) ListACMEOrders(cert string, limit int) ([]*ACMEOrder, error) {
	var all []*ACMEOrder
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucketACMEOrders).Cursor()
		p := prefix(cert)
		for k, v := c.Seek(p); k != nil && hasPrefix(k, p); k, v = c.Next() {
			var o ACMEOrder
			if err := jsonUnmarshal(v, &o); err != nil {
				return err
			}
			all = append(all, &o)
		}
		return nil
	})
	out := make([]*ACMEOrder, 0, len(all))
	for i := len(all) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, all[i])
	}
	return out, err
}

// ACMEOrdersSince lists the orders of every certificate started at or after t.
func (s *Store) ACMEOrdersSince(t time.Time) ([]*ACMEOrder, error) {
	var out []*ACMEOrder
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketACMEOrders).ForEach(func(_, v []byte) error {
			var o ACMEOrder
			if err := jsonUnmarshal(v, &o); err != nil {
				return err
			}
			if !o.At.Before(t) {
				out = append(out, &o)
			}
			return nil
		})
	})
	return out, err
}

// GetACMEOrder finds an order of cert by ID.
func (s *Store) GetACMEOrder(cert, id string) (*ACMEOrder, error) {
	os, err := s.ListACMEOrders(cert, 0)
	if err != nil {
		return nil, err
	}
	for _, o := range os {
		if o.ID == id {
			return o, nil
		}
	}
	return nil, ErrNotFound
}
