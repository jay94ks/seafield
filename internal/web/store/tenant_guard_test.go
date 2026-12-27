// SPDX-License-Identifier: Apache-2.0

package store

import "testing"

// Every bucket of web.db with what keeps the rows of an earlier tenant from a
// later tenant of the same name.
func TestEveryBucketHasATenantDecision(t *testing.T) {
	const (
		purged = "purged: tenant_purge.go removes the earlier rows"
		hidden = "history: hidden before TenantSince from all but system administrators"
		none   = "holds no record of a tenant"
	)
	decisions := map[string]string{
		"meta": none, "sessions": none, "prefs": none, "web-audit": hidden,
		"ops": hidden, "ops-by-state": hidden, "dns-history": hidden,
		"deploy-rollouts": purged, "archived": purged, "graph-layout": purged,
		"notifications": purged, "notify-prefs": purged, "standalone-origins": purged,
		"dns-domains": purged, "dns-managed": purged, "dns-publish": purged,
		// The automatic backup target.
		"web-settings":  purged,
		"dns-providers": none, "dns-servers": none, "acme-auto": none,
		// Certificates and orders name domains.
		"acme-certs": none, "acme-orders": none,
		// ExcludeTenants stays: it only keeps data from the AI.
		"ai-config":        none,
		"ai-model-catalog": none, "ai-usage": none, "ai-audit": none,
		"ai-conversations": purged, "ai-proposals": purged, "incidents": purged,
		"incident-policy": purged, "ai-guidelines": purged, "webhooks": purged,
		"webhook-links": purged, "webhook-deliveries": purged, "webhook-cd-checks": purged,
		"webhook-cd-check-history": purged, "mcp-servers": purged, "trash": purged,
		"vps-dns-holds": none, "owned-vps-warned": none, "provider-token-warned": none,
		"ops-alerts": purged, "ops-alert-meta": none, "vault-public-keys": purged,
		// Kept per account.
		"firewall-presets": none,
	}
	seen := map[string]bool{}
	for _, b := range allBuckets {
		name := string(b)
		seen[name] = true
		if decisions[name] == "" {
			t.Errorf("bucket %q has no decision: add it here and, if it holds rows of a tenant, clear or hide them", name)
		}
	}
	for name := range decisions {
		if !seen[name] {
			t.Errorf("decision for %q, which is not a bucket", name)
		}
	}
}
