// SPDX-License-Identifier: Apache-2.0

package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// conditionFailedAllowed counts each file's remaining state.ConditionFailed.
// ConditionFailed now means only a lost race (a revision, target or create
// CAS moved since the request was read). Every other refusal answers
// state.Refuse(reason), so the person sees why (refusal-reasons-todo.md).
// Lower a count when a site goes; raising one needs the new site to be a race,
// said so where it returns.
var conditionFailedAllowed = map[string]int{
	"app_bindings.go":                   2,
	"app_delivery.go":                   2,
	"app_delivery_overrides.go":         2,
	"app_delivery_sync.go":              2,
	"app_dns_retirement.go":             31,
	"app_local_services.go":             1,
	"app_network.go":                    2,
	"app_progress.go":                   2,
	"app_retirement_replay.go":          1,
	"app_step_replay.go":                1,
	"apps.go":                           10,
	"backup_stores.go":                  1,
	"bridge_report.go":                  1,
	"catalog.go":                        3,
	"cd_approvers.go":                   2,
	"cd_decision.go":                    3,
	"acme_responder.go":                 1,
	"port_permits.go":                   1,
	"checker_lifecycle.go":              1,
	"cluster_backup.go":                 2,
	"cluster_firewall.go":               2,
	"compact.go":                        1,
	"compact_report.go":                 2,
	"compat_pair.go":                    1,
	"credential_store.go":               3,
	"diagnostics_read.go":               1,
	"dns_records.go":                    2,
	"dns_upstreams.go":                  2,
	"egress.go":                         2,
	"external_registries.go":            1,
	"external_registry_reader.go":       2,
	"image_build.go":                    6,
	"image_build_cache_prune.go":        4,
	"image_build_cache_prune_report.go": 1,
	"image_build_draft_publish.go":      1,
	"image_build_generated.go":          4,
	"image_build_git_automatic.go":      1,
	"image_build_git_publish.go":        1,
	"image_build_git_watch.go":          1,
	"image_build_jobs.go":               8,
	"image_build_owner.go":              2,
	"image_cache.go":                    3,
	"image_cache_progress.go":           3,
	"image_merge.go":                    1,
	"ingress_applied.go":                2,
	"ingress_management.go":             2,
	"ingress_operations.go":             3,
	"ingress_routable_advance.go":       2,
	"ingress_tree.go":                   2,
	"ingress_tree_auto.go":              1,
	"managed_dns_projection.go":         4,
	"members.go":                        4,
	"network_leave_report.go":           1,
	"node_cleanup.go":                   2,
	"node_drain.go":                     5,
	"node_drain_volume.go":              2,
	"node_force.go":                     2,
	"node_identity.go":                  2,
	"node_key.go":                       7,
	"node_rejection_reasons.go":         1,
	"node_shell.go":                     1,
	"node_storage.go":                   2,
	"node_storage_report.go":            1,
	"nodejobs.go":                       2,
	"owned_vps.go":                      1,
	"provider_accounts.go":              1,
	"recovery_cards.go":                 1,
	"registries.go":                     4,
	"registry_maintenance.go":           1,
	"registry_maintenance_progress.go":  1,
	"registry_reports.go":               1,
	"resources.go":                      2,
	"root_grants.go":                    1,
	"route_dispatch.go":                 2,
	"route_retirement.go":               1,
	"standalone.go":                     1,
	"standalone_extend.go":              2,
	"standalone_policy.go":              2,
	"storage.go":                        1,
	"system_network_report.go":          3,
	"task_restart.go":                   3,
	"task_restart_progress.go":          1,
	"tenant_registry_sources.go":        4,
	"tenant_retirement.go":              1,
	"tunnel_reconnect.go":               2,
	"tunnel_reconnect_progress.go":      5,
	"vault.go":                          2,
	"vault_holder.go":                   1,
	"volume_archives.go":                4,
	"volume_backups.go":                 5,
	"volume_capacity.go":                2,
	"volume_create.go":                  2,
	"volume_delete.go":                  1,
	"volume_files.go":                   1,
	"volume_fixed_registration.go":      4,
	"volume_images.go":                  4,
	"volume_move_activate.go":           14,
	"volume_move_app.go":                3,
	"volume_move_reports.go":            4,
	"volume_moves.go":                   3,
	"volume_remote_fence.go":            1,
	"volume_restores.go":                3,
	"volume_retained_delete.go":         2,
	"volume_shares.go":                  1,
	"volumes.go":                        2,
	"virtual_apps.go":                   1,
	"vpn_addresses.go":                  1,
	"vps.go":                            1,
}

func TestConditionFailedOnlyForRaces(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(string(raw), "state.ConditionFailed")
		if n == 0 {
			continue
		}
		seen[name] = true
		switch allowed := conditionFailedAllowed[name]; {
		case n > allowed:
			t.Errorf("%s: %d state.ConditionFailed, %d allowed: a refusal that is not a race answers state.Refuse(reason)", name, n, allowed)
		case n < allowed:
			t.Errorf("%s: %d state.ConditionFailed, %d allowed: lower the count so it stays a ratchet", name, n, allowed)
		}
	}
	for name := range conditionFailedAllowed {
		if !seen[name] {
			t.Errorf("%s: no state.ConditionFailed left; drop it from conditionFailedAllowed", name)
		}
	}
}
