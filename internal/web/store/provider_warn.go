// SPDX-License-Identifier: Apache-2.0

package store

import bolt "go.etcd.io/bbolt"

var bucketProviderWarn = []byte("provider-token-warned")

// ProviderTokenWarn is the last token-expiry notice sent for a provider
// account (devel/design/provider-accounts.md §5): Days is the smallest
// threshold already sent for the token that expires at ExpiresAt. A new
// token moves ExpiresAt and the notices start over.
type ProviderTokenWarn struct {
	Account   string `json:"account"`
	ExpiresAt int64  `json:"expiresAt"`
	Days      int    `json:"days"`
}

// GetProviderTokenWarn returns the account's notice state (ErrNotFound when
// none was sent).
func (s *Store) GetProviderTokenWarn(account string) (*ProviderTokenWarn, error) {
	w := &ProviderTokenWarn{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket(bucketProviderWarn), []byte(account), w)
	})
	return w, err
}

// PutProviderTokenWarn stores or replaces the account's notice state.
func (s *Store) PutProviderTokenWarn(w *ProviderTokenWarn) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketProviderWarn), []byte(w.Account), w)
	})
}

// ListProviderTokenWarns returns every notice state.
func (s *Store) ListProviderTokenWarns() ([]*ProviderTokenWarn, error) {
	out := []*ProviderTokenWarn{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketProviderWarn).ForEach(func(_, v []byte) error {
			w := &ProviderTokenWarn{}
			if err := jsonUnmarshal(v, w); err != nil {
				return err
			}
			out = append(out, w)
			return nil
		})
	})
	return out, err
}

// DeleteProviderTokenWarn forgets a removed account (no error when none).
func (s *Store) DeleteProviderTokenWarn(account string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketProviderWarn).Delete([]byte(account))
	})
}
