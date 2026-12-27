// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var keyTenantSince = []byte("tenant-since")

// tenantRows are the buckets whose JSON rows name the tenant they belong to.
var tenantRows = [][]byte{
	bucketAIConversations, bucketAIProposals, bucketIncidents, bucketIncidentPolicy,
	bucketOpsAlerts, bucketWebhookCDChecks, bucketWebhookCDCheckHistory, bucketGuides,
	bucketDeployRollouts, bucketTrash, bucketNotify, bucketDNSManaged, bucketDNSPublish,
	bucketArchived,
}

// TenantSince is the creation time (Unix seconds) of a tenant made under a
// used name, as SyncTenantSince last saw it; 0 for any other tenant.
func (s *Store) TenantSince(tenant string) (int64, error) {
	var since map[string]int64
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		since, err = storedSince(tx)
		return err
	})
	return since[tenant], err
}

func storedSince(tx *bolt.Tx) (map[string]int64, error) {
	since := map[string]int64{}
	if err := getJSON(tx.Bucket(bucketMeta), keyTenantSince, &since); err != nil && err != ErrNotFound {
		return nil, err
	}
	return since, nil
}

// SyncTenantSince takes the cluster's creation times of the tenants made
// under used names. For each that is later than the one stored, the rows the
// earlier tenant of the name left are removed in the same transaction.
// Operation history and the audit log stay.
//
// The condition to keep: every bucket is listed in tenant_guard_test.go with
// what keeps an earlier tenant's rows from a later one of the name.
func (s *Store) SyncTenantSince(now map[string]int64) ([]string, error) {
	var changed []string
	known, err := s.tenantSinceDiffers(now)
	if err != nil || !known {
		return nil, err
	}
	err = s.update(func(tx *bolt.Tx) error {
		since, err := storedSince(tx)
		if err != nil {
			return err
		}
		for _, tenant := range slices.Sorted(maps.Keys(now)) {
			// A server that lags behind can answer an older time.
			if now[tenant] <= since[tenant] {
				continue
			}
			if err := purgeTenant(tx, tenant, time.Unix(now[tenant], 0)); err != nil {
				return err
			}
			since[tenant] = now[tenant]
			changed = append(changed, tenant)
		}
		return putJSON(tx.Bucket(bucketMeta), keyTenantSince, since)
	})
	return changed, err
}

func (s *Store) tenantSinceDiffers(now map[string]int64) (bool, error) {
	for tenant, at := range now {
		stored, err := s.TenantSince(tenant)
		if err != nil {
			return false, err
		}
		if at > stored {
			return true, nil
		}
	}
	return false, nil
}

// writtenSince reports whether a row was made at or after since: such a row is
// the current tenant's. A row's creation time decides where it has one,
// otherwise the latest time it carries.
func writtenSince(raw []byte, since time.Time) bool {
	var row map[string]json.RawMessage
	if json.Unmarshal(raw, &row) != nil {
		return false
	}
	var created, other time.Time
	for name, value := range row {
		var at time.Time
		switch strings.ToLower(name) {
		case "at", "createdat", "openedat", "submittedat":
			if json.Unmarshal(value, &at) == nil && at.After(created) {
				created = at
			}
		case "updatedat", "deletedat", "lastat", "publishedat", "archivedat":
			if json.Unmarshal(value, &at) == nil && at.After(other) {
				other = at
			}
		}
	}
	if created.IsZero() {
		created = other
	}
	return !created.IsZero() && !created.Before(since)
}

// earlierRows deletes the rows of b that match and were written before since.
func earlierRows(b *bolt.Bucket, since time.Time, match func(k, raw []byte) bool) error {
	var gone [][]byte
	if err := b.ForEach(func(k, raw []byte) error {
		if raw != nil && match(k, raw) && !writtenSince(raw, since) {
			gone = append(gone, slices.Clone(k))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, k := range gone {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

func rowTenant(raw []byte) string {
	var row struct {
		Tenant string `json:"tenant"`
		Scope  json.RawMessage
	}
	_ = json.Unmarshal(raw, &row)
	if row.Tenant != "" {
		return row.Tenant
	}
	var scope struct {
		Tenant string `json:"tenant"`
	}
	_ = json.Unmarshal(row.Scope, &scope)
	return scope.Tenant
}

func purgeTenant(tx *bolt.Tx, tenant string, since time.Time) error {
	named := func(_, raw []byte) bool { return rowTenant(raw) == tenant }
	// A webhook's links and deliveries go with it.
	hooks := map[string]bool{}
	if err := earlierRows(tx.Bucket(bucketWebhooks), since, func(k, raw []byte) bool {
		if rowTenant(raw) != tenant {
			return false
		}
		if !writtenSince(raw, since) {
			hooks[string(k)] = true
		}
		return true
	}); err != nil {
		return err
	}
	if err := earlierRows(tx.Bucket(bucketWebhookLinks), since, func(_, raw []byte) bool {
		var link struct{ Webhook string }
		_ = json.Unmarshal(raw, &link)
		return hooks[link.Webhook] || rowTenant(raw) == tenant
	}); err != nil {
		return err
	}
	if err := earlierRows(tx.Bucket(bucketWebhookDeliveries), since, func(k, _ []byte) bool {
		name, _, _ := strings.Cut(string(k), "\x00")
		return hooks[name]
	}); err != nil {
		return err
	}
	for _, name := range tenantRows {
		if err := earlierRows(tx.Bucket(name), since, named); err != nil {
			return err
		}
	}
	// Keyed by tenant first.
	prefix := joinKey(tenant, "")
	for _, name := range [][]byte{bucketGraphLayout, bucketSaOrigins, bucketVaultPublic} {
		if err := earlierRows(tx.Bucket(name), since, func(k, _ []byte) bool { return strings.HasPrefix(string(k), prefix) }); err != nil {
			return err
		}
	}
	return purgeTenantSettings(tx, tenant)
}

// purgeTenantSettings takes tenant out of the settings that list tenants.
func purgeTenantSettings(tx *bolt.Tx, tenant string) error {
	servers := tx.Bucket(bucketMCPServers)
	changed := map[string]MCPServer{}
	if err := servers.ForEach(func(k, raw []byte) error {
		var m MCPServer
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		found := false
		without := func(list []string) []string {
			if !slices.Contains(list, tenant) {
				return list
			}
			found = true
			return slices.DeleteFunc(list, func(t string) bool { return t == tenant })
		}
		// A list left empty names no tenant; "all" is a flag of its own.
		m.Users.Tenants = without(m.Users.Tenants)
		for _, t := range m.Tools {
			t.Tenants = without(t.Tenants)
		}
		if found {
			changed[string(k)] = m
		}
		return nil
	}); err != nil {
		return err
	}
	for k, m := range changed {
		if err := putJSON(servers, []byte(k), m); err != nil {
			return err
		}
	}
	domains := tx.Bucket(bucketDNSDomains)
	assigned := map[string]DNSDomain{}
	if err := domains.ForEach(func(k, raw []byte) error {
		var d DNSDomain
		if json.Unmarshal(raw, &d) == nil && slices.ContainsFunc(d.Assignments, func(a DNSAssignment) bool { return a.Tenant == tenant }) {
			d.Assignments = slices.DeleteFunc(d.Assignments, func(a DNSAssignment) bool { return a.Tenant == tenant })
			assigned[string(k)] = d
		}
		return nil
	}); err != nil {
		return err
	}
	for k, d := range assigned {
		if err := putJSON(domains, []byte(k), d); err != nil {
			return err
		}
	}
	// AI settings' ExcludeTenants stays: an exclusion only keeps data from the
	// AI, until an administrator removes it.
	prefs := tx.Bucket(bucketNotifyPrefs)
	unmuted := map[string]NotifyPrefs{}
	if err := prefs.ForEach(func(k, raw []byte) error {
		var p NotifyPrefs
		if json.Unmarshal(raw, &p) == nil && slices.Contains(p.MutedTenants, tenant) {
			p.MutedTenants = slices.DeleteFunc(p.MutedTenants, func(t string) bool { return t == tenant })
			unmuted[string(k)] = p
		}
		return nil
	}); err != nil {
		return err
	}
	for k, p := range unmuted {
		if err := putJSON(prefs, []byte(k), p); err != nil {
			return err
		}
	}
	var backup AutoBackup
	settings := tx.Bucket(bucketSettings)
	if err := getJSON(settings, keyAutoBackup, &backup); err == ErrNotFound || err == nil && backup.Tenant != tenant {
		return nil
	} else if err != nil {
		return err
	}
	// The scheduled backup wrote to the earlier tenant's volume.
	backup.Enabled, backup.Tenant, backup.Volume, backup.Last = false, "", "", nil
	return putJSON(settings, keyAutoBackup, backup)
}
