// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"testing"
)

// s3Books are the books whose Actions S3 moved out of the switch.
var s3Books = []string{CertRecordsKey, ACMEResponderKey, PortPermitsKey, IngressManagementKey, ImageBuildKey, RegistryMaintenanceKey, ExternalRegistriesKey, AppsKey, RegistriesKey, LifecycleKey, NodeStorageKey, VaultKey, VolumesKey, MembersKey, ResourcesKey, CatalogKey}

// legacyCommandKey is CommandKey as it was before S3 moved its action lists
// into each Book's Actions, kept verbatim so the move is checked against it.
func legacyCommandKey(action string) string {
	// The books that declared Actions before S3 (none of them in the switch).
	if b, ok := actionBook(action); ok && !slices.Contains(s3Books, b.Key) {
		return b.Key
	}
	switch action {
	case "create-cert-record", "disable-cert-record", "destroy-cert-record":
		return CertRecordsKey
	case "set-acme-responder":
		return ACMEResponderKey
	case GrantPortPermitAction, RevokePortPermitAction:
		return PortPermitsKey
	case GrantTransitPermitAction, RevokeTransitPermitAction:
		return TransitPermitsKey
	case "set-node-gateways", "set-ingress-balance", "drain-ingress", "undrain-ingress", "ingress-block", "ingress-unblock", "ingress-block-extend", "put-cluster-app-route", "remove-cluster-app-route":
		return IngressManagementKey
	case ImageBuildCachePruneAction:
		return ImageBuildKey
	case "begin-image-build", "cancel-image-build", "delete-image-build-job":
		return ImageBuildKey
	case "delete-build-version":
		return ImageBuildKey
	case AdoptImageBuildPolicyAction, AdoptImageBuildContextAction, "set-image-build-policy", "delete-image-build-policy", "put-build-context", "delete-build-context", "publish-build-draft", "publish-build-git", "publish-build-zip":
		return ImageBuildKey
	case "delete-registry-image", "gc-registry", RegistryPruneAction:
		return RegistryMaintenanceKey
	case "put-external-registry", AdoptExternalRegistryAction, "delete-external-registry", "bind-external-registry", "unbind-external-registry":
		return ExternalRegistriesKey
	case "override-app", "release-app-override":
		return AppsKey
	case "put-registry", "start-registry", "stop-registry", "delete-registry", AdoptRegistryAction:
		return RegistriesKey
	case AdoptCheckerPolicyAction, "set-lifecycle-policy", "put-lifecycle-script", "retire-lifecycle-script", "delete-lifecycle-script":
		return LifecycleKey
	case "add-node-storage", AdoptStorageAction, "set-node-storage-policy", "set-node-archive-default", "drain-node-storage", "remove-node-storage":
		return NodeStorageKey
	case "vault-init", AdoptGroupAction, AdoptSecretAction, "vault-create", "vault-acl", "vault-reorder", "vault-move", "vault-approval-age", "vault-registry-shared", "vault-set-profile", "vault-prepare-write", "vault-dispatch-write", "vault-observe-write", "vault-publish-write", "vault-abandon-write", "vault-rotate-writes", "vault-revoke", "vault-retire", "vault-set-issuer", "vault-commit-approval", "vault-revoke-approval":
		return VaultKey
	case "standalone-extend", "standalone-stop", "standalone-start", "standalone-restart", "standalone-up", "standalone-pin", "standalone-remove", "put-app-local-services", "clear-app-local-services", "cd-approve", "cd-reject", "grant-cd-approver", "revoke-cd-approver", "restart-task", "begin-app-upload", "put-app-part", "abort-app-upload", "begin-app", "down-app", "resume-app-retirement", "resume-app-step", "rotate-app-history", "delete-app", "sync-app", "recover-app", "replan-app", "configure-app-cd", "pause-app-cd", "resume-app-cd", "abandon-app-sync", AdoptAppAction:
		return AppsKey
	case "volume-file-put", "volume-file-list", "volume-file-get", "volume-file-delete", "begin-volume-move", "cancel-volume-move", "commit-volume-move", "begin-volume-create", AdoptVolumeAction, "register-fixed-volume", "cancel-volume-create", "unregister-fixed-volume", "delete-volume", "delete-retained-volume", "create-volume", "acquire-volume", "release-volume", "set-volume-capacity", "set-volume-backup-limit", "begin-volume-backup", "cancel-volume-backup", "delete-volume-backup", "begin-volume-restore", "cancel-volume-restore", "archive-volume", "cancel-volume-archive", "unarchive-volume", "discard-volume-archive", "set-volume-archive-admin-key":
		return VolumesKey
	case "rotate-ledger":
		return StorageKey
	case "rotate-node-identity", "set-node-endpoint", "drain-node", "cordon-node", AdoptNodeAction, "uncordon-node", "invite-node", "cancel-node-invite", "abort-node-join", "promote-node", "demote-node", "isolate-node", "restore-node", "remove-node", "force-remove-node", "resume-node-operation", "rotate-node-operations":
		return MembersKey
	case "set-node-quota", "reserve-task", "drain-reservation", "release-reservation", "create-tun-network", AdoptNetworkAction, AdoptNetworkDNSAction, AdoptQuotaAction, "join-tun-network", "leave-tun-network", "set-network-toggle", "set-network-packet-queue", "set-network-transit", "configure-network-dns", "plan-network-change", "cancel-network-change", "fence-network-change", "commit-network-change", "reconfigure-tun-network", "propose-route", "approve-route", "withdraw-route", "create-virtual-bridge", "approve-virtual-bridge", "close-virtual-bridge", "drain-network":
		return ResourcesKey
	default:
		return CatalogKey
	}
}

// TestCommandKeyMatchesLegacySwitch pins every known action (every typed
// payload plus every booked action) to the key the old switch gave it.
func TestCommandKeyMatchesLegacySwitch(t *testing.T) {
	actions := map[string]bool{"": true, "unknown-action": true, "set-node-cli-policy": true}
	for action := range inputPayloads {
		actions[action] = true
	}
	for action := range bookByAction {
		actions[action] = true
	}
	for action := range actions {
		if got, want := CommandKey(action), legacyCommandKey(action); got != want {
			t.Errorf("CommandKey(%q) = %q, legacy %q", action, got, want)
		}
	}
}
