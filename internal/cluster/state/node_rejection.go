// SPDX-License-Identifier: Apache-2.0

package state

import "unicode/utf8"

// Typed node refusals are ordinary retained operation results. Existing Code
// values remain fixed; the reason is public deterministic metadata, not a
// second operation/rejection store or a retry permission.
const (
	NodeLastVoter Code = LedgerFull + 1 + iota
	NodeQuorumLoss
	NodeOperationPending
	NodeFixedVolumePresent
	NodeStorageNotDrained
	NodeSelfRemoval
	NodeNativeUnsettled
	NodeTasksPresent
	NodeConfigurationPending
	NodeStillResponding
	NodeShellDisabled
	NodeShellNotReady
	NodeShellLimit
	NodeShellUnreachable
	// NetworkSystemRange: a workspace network's subnet or tunnel address
	// overlaps the system network range.
	NetworkSystemRange
	// The virtual bridge refusals (devel/design/virtual-bridge.md): the
	// two networks already have a bridge, the other network does not take
	// bridges (bridge-inbound off), a bridged network is changing, or a
	// network's last member cannot leave while a bridge is attached.
	BridgeExists
	BridgePeerClosed
	NetworkChanging
	BridgeAttached
	// IngressLimitExceeded: a route limit the operator wrote is above the
	// tenant's ingress limit on that node (registry ingress mapping).
	IngressLimitExceeded
	// RegistryAuthorityInUse and RegistryPortInUse: another registry
	// already serves that authority, or that node port.
	RegistryAuthorityInUse
	RegistryPortInUse
	// VolumeInUse: a Volume an app, registry or other consumer still holds
	// cannot be deleted or unregistered.
	VolumeInUse
	// TenantQuotaMissing and NetworkLimitReached: a network member's node
	// has no limit for that tenant (sfcli tenant quota set), or the limit's
	// network count (node-wide or the tenant's) is used up.
	TenantQuotaMissing
	NetworkLimitReached
	// PacketQueueOverLimit: a network's packet_queue setting is above the
	// node or tenant packet queue limit on one of its servers.
	PacketQueueOverLimit
	// VolumeSizeRequired, VolumeLimitMissing and VolumeLimitOwnerChanged: a
	// new Volume reservation on a node with a volume limit needs a size; a
	// sized one needs the node's limit (sfcli volume backup limits set); the
	// limit was set under a node key that has since changed.
	VolumeSizeRequired
	VolumeLimitMissing
	VolumeLimitOwnerChanged
	// SecretNameReserved and SecretAppScope: a vault create used a reserved
	// name (app, tenant, cluster, group, apps or an app-scope ID shape), or a
	// create/move/revoke crossed an app scope (devel/design/app-secrets.md).
	SecretNameReserved
	SecretAppScope
	// UserEnabled, UserIDRetired and AccountTombstonesFull: account delete
	// (access.DeleteUser) needs a turned-off account; a deleted account's
	// ID is never given to a new one; the catalog keeps no more deleted IDs.
	UserEnabled
	UserIDRetired
	AccountTombstonesFull
	// BackupStorePathReserved and BackupStoreInUse: a node-path backup
	// store may not be at, under or over a system directory, sfcd's own
	// state or a storage root of its node; a store a backup still uses
	// cannot be removed (devel/design/backup-stores.md).
	BackupStorePathReserved
	BackupStoreInUse
	// TaskIdentityChanged, TaskNotDesiredRunning and TaskRestartPending: an
	// app-task-policy restart names a container that is no longer the
	// Task's (native, generation, revision or start changed, or it is not
	// exited), a Task its app no longer wants running (down, retiring,
	// syncing, removed), or a Task that already has a restart in progress or
	// one for the same stop.
	TaskIdentityChanged
	TaskNotDesiredRunning
	TaskRestartPending
	// CompatTokensFull: an account holds access.MaxCompatTokens compat
	// tokens; delete one first.
	CompatTokensFull
	// CompatRefreshUnknown: a refresh rotation names a refresh that is
	// neither the token's current nor its previous one (another rotation
	// came first).
	CompatRefreshUnknown
	// CompatFederationFull: an account holds access.MaxCompatFederations
	// compat-federation credentials; delete one first.
	CompatFederationFull
	// RegistryVolumeNotReady: a put-registry names a Volume that is still
	// being created (Reserved or Creating); wait until it is Ready.
	RegistryVolumeNotReady
	// NodeNameNotCleaned: a create-vps-node names a node that left the
	// cluster whose records 'sfcli node cleanup' has not let go of yet.
	NodeNameNotCleaned
	// NotMet: the change was read against the current revision, but a
	// condition it needs does not hold (a root not closed yet, a server in
	// another phase, a name taken). Result.Reason says which, in the
	// reducer's own words (Refuse). ConditionFailed keeps meaning only that
	// the revision the change was prepared against moved (a CAS loss), so a
	// client may read again and resend on ConditionFailed but never on
	// NotMet (root problems 4 and 5, 2026-12-05).
	NotMet
)

// MaxRefusalReason bounds the reason a reducer gives with Refuse.
const MaxRefusalReason = 200

// refusalKey is the writes key a reducer's refusal reason travels in: no
// committed key is empty, and writes are dropped on any refusal.
const refusalKey = ""

// Refuse is a reducer's answer for a change whose condition does not hold:
// NotMet with reason, a short constant English sentence naming what does
// not hold (it is stored in the request ledger, so it must be the same on
// every replica: no values from outside the committed state).
func Refuse(reason string) (map[string][]byte, Code) {
	return map[string][]byte{refusalKey: []byte(reason)}, NotMet
}

// refusalReason is the reason a reducer gave with Refuse, cut to
// MaxRefusalReason; a NotMet without one says so plainly.
func refusalReason(writes map[string][]byte) string {
	reason := string(writes[refusalKey])
	if reason == "" || !utf8.ValidString(reason) {
		return "a condition the change needs does not hold"
	}
	if len(reason) > MaxRefusalReason {
		reason = reason[:MaxRefusalReason]
		for !utf8.ValidString(reason) {
			reason = reason[:len(reason)-1]
		}
	}
	return reason
}

// Retryable reports whether a refused change may be read again and sent
// again as is: only a lost revision race (ConditionFailed) is.
func (c Code) Retryable() bool { return c == ConditionFailed }

func RejectionReason(code Code) string {
	switch code {
	case NodeLastVoter:
		return "LAST_VOTER"
	case NodeQuorumLoss:
		return "QUORUM_LOSS"
	case NodeOperationPending:
		return "NODE_OPERATION_PENDING"
	case NodeFixedVolumePresent:
		return "FIXED_VOLUME_PRESENT"
	case NodeStorageNotDrained:
		return "NODE_STORAGE_NOT_DRAINED"
	case NodeSelfRemoval:
		return "SELF_REMOVAL"
	case NodeNativeUnsettled:
		return "NATIVE_UNSETTLED"
	case NodeTasksPresent:
		return "TASKS_PRESENT"
	case NodeConfigurationPending:
		return "CONFIGURATION_NOT_INSTALLED"
	case NodeStillResponding:
		return "NODE_RESPONDING"
	case NodeShellDisabled:
		return "node-shell-disabled"
	case NodeShellNotReady:
		return "node-shell-not-ready"
	case NodeShellLimit:
		return "limit"
	case NodeShellUnreachable:
		return "node-unreachable"
	case NetworkSystemRange:
		return "system-range-overlap"
	case BridgeExists:
		return "bridge-exists"
	case BridgePeerClosed:
		return "peer-closed"
	case NetworkChanging:
		return "network-changing"
	case BridgeAttached:
		return "bridge-attached"
	case IngressLimitExceeded:
		return "INGRESS_LIMIT_EXCEEDED"
	case RegistryAuthorityInUse:
		return "REGISTRY_AUTHORITY_IN_USE"
	case RegistryPortInUse:
		return "REGISTRY_PORT_IN_USE"
	case VolumeInUse:
		return "VOLUME_IN_USE"
	case TenantQuotaMissing:
		return "TENANT_QUOTA_MISSING"
	case NetworkLimitReached:
		return "NETWORK_LIMIT_REACHED"
	case PacketQueueOverLimit:
		return "PACKET_QUEUE_OVER_LIMIT"
	case VolumeSizeRequired:
		return "VOLUME_SIZE_REQUIRED"
	case VolumeLimitMissing:
		return "VOLUME_LIMIT_MISSING"
	case VolumeLimitOwnerChanged:
		return "VOLUME_LIMIT_OWNER_CHANGED"
	case SecretNameReserved:
		return "SECRET_NAME_RESERVED"
	case SecretAppScope:
		return "SECRET_APP_SCOPE"
	case UserEnabled:
		return "USER_ENABLED"
	case UserIDRetired:
		return "USER_ID_RETIRED"
	case AccountTombstonesFull:
		return "ACCOUNT_TOMBSTONES_FULL"
	case BackupStorePathReserved:
		return "BACKUP_STORE_PATH_RESERVED"
	case BackupStoreInUse:
		return "BACKUP_STORE_IN_USE"
	case TaskIdentityChanged:
		return "TASK_IDENTITY_CHANGED"
	case TaskNotDesiredRunning:
		return "TASK_NOT_DESIRED_RUNNING"
	case TaskRestartPending:
		return "TASK_RESTART_PENDING"
	case CompatTokensFull:
		return "COMPAT_TOKENS_FULL"
	case CompatRefreshUnknown:
		return "COMPAT_REFRESH_UNKNOWN"
	case CompatFederationFull:
		return "COMPAT_FEDERATION_FULL"
	case RegistryVolumeNotReady:
		return "REGISTRY_VOLUME_NOT_READY"
	case NodeNameNotCleaned:
		return "NODE_NAME_NOT_CLEANED"
	}
	return ""
}
func ValidResultCode(code Code) bool { return code <= NotMet }
func (r Result) ValidReason() bool {
	if r.Code == NotMet {
		return r.Reason != "" && len(r.Reason) <= MaxRefusalReason && utf8.ValidString(r.Reason)
	}
	return ValidResultCode(r.Code) && r.Reason == RejectionReason(r.Code)
}
