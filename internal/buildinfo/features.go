// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Feature is one version of one feature set (Jay 2026-11-28: nodes compare a
// per-major internal feature set instead of version numbers).
//
//   - Group (uint8) sorts similar feature sets; it decides nothing by itself.
//   - Set (uint8, within its group) is one capability. A build announces every
//     version of it that it speaks, so its list is its compatible range.
//   - Version (uint16) is the unit of compatibility: a frame, a Raft entry or
//     an API field added by v2 is used only when both ends (or every member)
//     announce v2.
//   - Postfix (a short string such as "preview") marks a version outside the
//     compatibility promise: it is used only when both ends announce exactly
//     the same feature, may change or vanish in the next build, and is never
//     written into Raft. The stable version takes over when it lands.
//
// It is written group-set-vN[-postfix] with the table's names, such as
// network-transit-v1 or network-transit-v1-preview. The numbers make one
// 32-bit code (Code: group, set, version from the top byte down), so a
// version range of one set is a plain integer comparison (Range); the wire
// carries the code and the postfix (Encode).
//
// Matching (Jay 2026-11-28 08:32 KST): no postfix means the postfix
// "mainline" (Mainline), and two features match only with the same postfix.
// Mainline versions are compared by code, so a range of them is an integer
// comparison; any other postfix matches only the same code exactly, and no
// range includes it. Mainline is stored as the empty postfix: it is never
// written out, and Normalize turns an explicit "mainline" into "".
// Postfixes are case-insensitive and always written in lowercase.
//
// Rules within a major: numbers and names, once used, keep their meaning
// and are never reused; everything a build of this major can do without a
// feature is the major's baseline (0.1.0); the next major starts a new
// table. A build may stop announcing a set's oldest versions (the minimum
// may rise within a major, but only in a release that raises minor, or in
// any release for an urgent fix such as a security flaw; Jay 2026-11-28
// 08:33–08:34 KST), and the table keeps every version ever
// defined so its numbers stay taken. Features are live per node: peers
// exchange them in the SFCP handshake and the cluster's set is the intersection over its members,
// computed in memory, never stored in Raft (devel/design/upgrades.md 3-1).
type Feature struct {
	Group   uint8
	Set     uint8
	Version uint16
	Postfix string
}

// The major-0 group and set numbers.
const (
	GroupNetwork uint8 = 1
	// GroupIngress holds one set per ingress Routable module/kind, named
	// "<module>-<kind>" (devel/design/ingress-mappable-slots.md, Routable
	// Kind와 X10): `registry/forward:v2` is ingress-registry-forward-v2. The
	// 0.1.0 kinds are the baseline, so a set gets its table entry only with
	// the first tag after it.
	GroupIngress uint8 = 2
	// GroupCertificate holds the cluster certificate store's ops and fields.
	GroupCertificate uint8 = 3
	// GroupAccount holds the user account and credential changes (user
	// account contract (1), external-compat contract (2)). Its set numbers
	// are taken in advance (tech lead 2026-11-30): credential-revisions 1,
	// session-renew 2, compat-credentials 3, compat-federation 4,
	// recovery-cards 5.
	GroupAccount uint8 = 4
	// GroupState holds the state machine's own ledger rules.
	GroupState uint8 = 5
	// GroupImage holds image rules: trust, pulls.
	GroupImage uint8 = 6
	// GroupApp holds app deploy changes (6 is the image group).
	GroupApp uint8 = 7
	// GroupStorage holds where the cluster keeps data outside Volumes:
	// backup stores (devel/design/backup-stores.md). 7 is taken by the
	// app group (tech lead 2026-12-01).
	GroupStorage uint8 = 8
	// GroupDNS holds the domain records the cluster publishes
	// (devel/design/dns-records.md).
	GroupDNS uint8 = 9
	// GroupMember holds membership (node join/leave) rules.
	GroupMember uint8 = 10

	SetNetworkTransit uint8 = 1
	// SetNetworkRotatedClosure is a network leave signed by an earlier key
	// of the leaving server (node rotate-key, NK4).
	SetNetworkRotatedClosure uint8 = 2
	// SetNetworkDrainedTunnels is a system network route rewrite that keeps
	// a draining member's TUN drained.
	SetNetworkDrainedTunnels uint8 = 3
	// SetNetworkLeaveDNS is a managed DNS view that leaves a leaving
	// (draining) member out instead of refusing the whole view.
	SetNetworkLeaveDNS uint8 = 4
	// SetNetworkLeaveDNSApplied is the owner's report that its DNS instance
	// applied a view without a leaving member, which ends the instance's
	// coverage of that member.
	SetNetworkLeaveDNSApplied uint8 = 5
	// SetIngressTree is the ingress tree's own ops and fields (not a
	// Routable kind).
	SetIngressTree uint8 = 1
	// SetCertificateStore is the certificate store actions (control/
	// certificates).
	SetCertificateStore uint8 = 1
	// SetAccountCredentialRevisions is per-credential revisions
	// (access.Catalog.WithCredentialRevisions).
	SetAccountCredentialRevisions uint8 = 1
	// SetAccountSessionRenew is the session length and renewal: the login
	// Lifetime, the session-renew method and stream frame.
	SetAccountSessionRenew uint8 = 2
	// SetAccountCompatCredentials is external-compat credentials
	// (access/compat_credentials.go).
	SetAccountCompatCredentials uint8 = 3
	// SetStateLedgerRotation is rotate-ledger's quiescence check.
	SetStateLedgerRotation uint8 = 1
	// SetStateTombstonePurge is the removal of the deleted control checkpoint
	// blob parts (tombstones) the books leave in the state.
	SetStateTombstonePurge uint8 = 2
	// SetStateLedgerRelease is the release of a user's own settled request
	// receipts (state/ledger_release.go).
	SetStateLedgerRelease uint8 = 3
	// SetStateRefusalCodes is the code a NotMet receipt carries next to its
	// committed reason (state.Result.ReasonCode).
	SetStateRefusalCodes uint8 = 4
	// SetAccountCompatFederation is external JWT exchange (Credential
	// Method compat-federation), the set reserved for it.
	SetAccountCompatFederation uint8 = 4
	// SetAccountRecoveryCards is recovery cards
	// (access.Catalog.WithRecoveryCards).
	SetAccountRecoveryCards uint8 = 5
	// SetAccountDelete is account delete (delete-user, account ID
	// tombstones; access.Catalog.DeleteUser).
	SetAccountDelete uint8 = 6
	// SetAccountSelfPassword is a password that replaces the account's
	// enabled one (an administrator's reset) or that the account sets itself
	// (issue-initial-credential with Replace or Self).
	SetAccountSelfPassword uint8 = 7
	// SetImageTrustPrefix is tenant trust path prefixes (PREFIX/**).
	SetImageTrustPrefix uint8 = 1
	// SetAppTaskImageDigest is the digest a Task's container was made from
	// in its owner observation (containerops.TaskFact.ImageDigest,
	// devel/design/image-tags.md step 5).
	SetAppTaskImageDigest uint8 = 1
	// SetAppTaskEngineRestart is the owner report that starts an app Task
	// again after the engine (not the app) stopped it (control/
	// app_task_policy.go).
	SetAppTaskEngineRestart uint8 = 2
	// SetAppIngressDomainPermit is an app ingress step that listens only on
	// shared gateway listeners: the domain's owner or approval is its permit,
	// not the tenant's AllowedNodes on the gateway node (Jay 2026-11-28,
	// tenant-domains).
	SetAppIngressDomainPermit uint8 = 5
	// SetAppCarriedRelease is the release of a binding whose Task was
	// updated in place (same generation) but never carried to the new
	// position before the app retired (control/app_bindings.go
	// carryingClaim).
	SetAppCarriedRelease uint8 = 3
	// SetAppIngressSharedRuntime is the app ingress step whose shared gateway
	// listeners changed, planned as a RuntimeUpdate (deployment.
	// IngressRuntimeUpdate) instead of a Replace no deploy can run.
	SetAppIngressSharedRuntime uint8 = 4
	// SetAppObservationFacts is the owner observation that holds facts only:
	// no check clock (AppChecks.ValidUntil, TaskFact.LastCheck.At), so a renewal
	// is never a new fact (devel/design/r14-observation-facts.md).
	SetAppObservationFacts uint8 = 7
	// SetAppWorkloadMemoryBudget is the per-node workload memory budget: a
	// system reserve, soft limits (memory.high) and a swap allowance per
	// workload, and the verdict that counts them (Jay 2026-12-13).
	SetAppWorkloadMemoryBudget uint8 = 8
	// SetAppNodeMemoryOverrides is the node's own reserve and workload swap
	// budget (node.yaml memory.reserve, memory.workloadSwap) in its committed
	// hardware row, so the planner budgets by the values the node enforces.
	SetAppNodeMemoryOverrides uint8 = 9
	// SetAppIngressGatewayGrant is an app ingress node that only gateways:
	// the plan gives it no network step (the backend grant reaches the
	// backends).
	SetAppIngressGatewayGrant uint8 = 10
	// SetAppNetworkRefOwnShare is the plan comparing an app's network
	// reference by the owner's own share, so another member joining or
	// leaving does not replace every Task.
	SetAppNetworkRefOwnShare uint8 = 11
	// SetAppGatewayStepNode is the progress and approval paths judging a
	// gateway-only step by the node the plan's StepNode names (no grant node),
	// as begin-app already does.
	SetAppGatewayStepNode uint8 = 12
	// SetAppDelete is the delete-app action: the record of a down app is
	// removed once nothing holds it.
	SetAppDelete uint8 = 14
	// SetAppGatewayApproval is the pre-begin Group approval planning
	// recompiling a gateway plan with the verdicts its plan recorded.
	SetAppGatewayApproval uint8 = 13
	// SetAppGatewayBackendGrant is the ingress goal of a gateway-only node
	// resolved without a network reference of its own: its backends are
	// reached through the owner's grant.
	SetAppGatewayBackendGrant uint8 = 15
	// SetAppGatewayConsumer is the network consumer demand of a granted
	// gateway backend: none (no network edge), from the first applied entry
	// that carries it.
	SetAppGatewayConsumer uint8 = 16
	// SetAppReplaceAll is the explicit whole-replacement deploy: one stop of
	// a cross-node closure, then the new generations in depends_on order.
	SetAppReplaceAll uint8 = 17
	// SetAppFollowedAbsent is the network consumer demand of an ingress
	// listener whose followed singleton Task is gone (a whole replacement
	// stopped it): none, from the first applied entry that carries it.
	SetAppFollowedAbsent uint8 = 18
	// SetAppInputsCarry is the in-place update of an inputs stage under a
	// bound Task: the Task's binding source follows the stage to its newer
	// revision instead of refusing every report of the stage, and a full
	// report ledger drops refused receipts.
	SetAppInputsCarry uint8 = 19
	// SetAppBindingNeeds is the deploy plan that replaces a Task whose live
	// binding's needs differ from the needs of the new plan (a trust or
	// registry-source change), so the running container reads the new ones.
	SetAppBindingNeeds uint8 = 20
	// SetAppIngressDefaults is the deploy plan whose ingress limits start at
	// the raised defaults (256 concurrent requests, 1024 connections).
	SetAppIngressDefaults uint8 = 21
	// SetAppIngressRouteSet is the app ingress step whose set of routes
	// changed (a route added, removed or reordered, the services it reaches
	// the same): updated in place, not replaced.
	SetAppIngressRouteSet uint8 = 22
	// SetAppIngressServiceSet is the app ingress step whose set of services
	// changed (a service joined or left, the others unchanged): updated in
	// place, the native keeping its identity.
	SetAppIngressServiceSet uint8 = 33
	// SetAppSurgeLateReport is the finish of a surge wave's retirement after
	// the new generation reported between the original's Gone and the finish.
	SetAppSurgeLateReport uint8 = 24
	// SetAppIngressLineClose is the deploy that removes an app ingress whose
	// lines left the file, with prune or without.
	SetAppIngressLineClose uint8 = 25
	// SetAppTagHoldPlan is the replacement waves of a deploy that held for its
	// tags and found none moved.
	SetAppTagHoldPlan uint8 = 26
	// SetAppHeldReplan is the resolve-images entry that always takes a held
	// deploy out of its hold.
	SetAppHeldReplan uint8 = 76
	// SetAppSurgeDown is the down of an app whose deploy runs old and new
	// generations side by side.
	SetAppSurgeDown uint8 = 27
	// SetAppDeploymentTakeover is the deploy that takes over a rollout still
	// surging its first wave, and the report that the generation it left
	// behind is gone.
	SetAppDeploymentTakeover uint8 = 28
	// SetAppFailedBase is the replacement of a Task the failed deploy before
	// it never applied.
	SetAppFailedBase uint8 = 29
	// SetAppSurgeNeeds is a surge replacement that also runs the new steps
	// its Tasks depend on.
	SetAppSurgeNeeds uint8 = 30
	// SetAppWaveSplit is the replacement plan that gives a node's Tasks that
	// may surge a wave of their own.
	SetAppWaveSplit uint8 = 41
	// SetAppWaveSplitAdded is that plan for a node that also gets a new Task.
	SetAppWaveSplitAdded uint8 = 45
	// SetAppVolumeWait is the server report of running containers whose
	// volume disk was taken out, or is back and waits for a restart.
	SetAppVolumeWait uint8 = 52
	// SetAppOneShotWave is the replacement wave of a Task that runs once and
	// exits.
	SetAppOneShotWave uint8 = 31
	// SetAppRegistryServerID is a put-registry of a registry on a server
	// whose id starts with a digit.
	SetAppRegistryServerID uint8 = 34
	// SetAppSurgeIngress is the report and permit of a listener that a
	// surge replacement changes in a later step.
	SetAppSurgeIngress uint8 = 35
	// SetAppReplicaServerID is a managed DNS name of a replica on a server
	// whose id starts with a digit.
	SetAppReplicaServerID uint8 = 37
	// SetAppImageFirst is the replacement wave that stops containers first:
	// it starts once its servers have the new images.
	SetAppImageFirst uint8 = 44
	// SetAppRetiredBackendReport is the retirement that drops a generation it
	// lets go from the listeners' stored observations.
	SetAppRetiredBackendReport uint8 = 46
	// SetAppLostListener is the record that the node of an app's ingress
	// listener was removed by force.
	SetAppLostListener uint8 = 47
	// SetAppMaintenance is the ingress tree's maintenance record of an app
	// (maintenance-set, maintenance-clear).
	SetAppMaintenance uint8 = 48
	// SetAppStandaloneAgain is a standalone-policy report that reads a kept
	// container by the newest deploy and starts again after a canceled start.
	SetAppStandaloneAgain uint8 = 68
	// SetAppOneShotEdge is the replacement that leaves a Task running when
	// only the run-once Task it waited for is replaced.
	SetAppOneShotEdge uint8 = 36
	// SetAppTaskStart is an observe report of an app Task's container
	// started again after the engine stopped it.
	SetAppTaskStart uint8 = 51
	// SetAppKeptTaskStart is a restart of an app Task whose container a
	// later deploy kept.
	SetAppKeptTaskStart uint8 = 58
	// SetAppWaitFor is x-sfc.wait_for of a service.
	SetAppWaitFor uint8 = 66
	// SetAppExitCheck is a lifecycle check of phase exit.
	SetAppExitCheck uint8 = 67
	// SetAppPauseWait lets a begin-app be accepted for a paused server.
	SetAppPauseWait uint8 = 79
	// SetAppSurgeDependents gives an unchanged Task that is replaced with what
	// it depends on addresses of its own, so both surge.
	SetAppSurgeDependents uint8 = 74
	// SetAppSurgeReplan surges a Task replaced for a moved tag or a changed
	// binding need.
	SetAppSurgeReplan uint8 = 75
	// SetAppTenantNameReuse is a create-tenant entry over a deleted tenant.
	SetAppTenantNameReuse uint8 = 78
	// SetAppDeletedNameReuse is a put over a deleted registry or Volume.
	SetAppDeletedNameReuse uint8 = 84
	// SetAppFolderBuild is the folder transfer of `sfcli build <folder>` and
	// the publication of a ZIP saved by it (publish-build-zip).
	SetAppFolderBuild uint8 = 70
	// SetAppSurgeNewListener is a surge wave that does not wait for a listener
	// the deploy adds and has not sent yet.
	SetAppSurgeNewListener uint8 = 81
	// SetAppHeldListenerDrain is a wave rollout in which a listener replaced
	// in a later wave counts as the committed one when the originals it
	// drained are stopped.
	SetAppHeldListenerDrain uint8 = 83
	// SetAppTakeoverInputs is a takeover that keeps the private inputs of a
	// container it keeps.
	SetAppTakeoverInputs uint8 = 82
	// SetAppSecretScopePins is a plan with secrets of the app's own scope read
	// again as it was stored.
	SetAppSecretScopePins uint8 = 88
	// SetAppTakeoverSources is a takeover that keeps the record of every
	// earlier rollout a running container still comes from.
	SetAppTakeoverSources uint8 = 89
	// SetAppDownRemoved is a release-inputs report of a Task the current
	// deploy removes.
	SetAppDownRemoved uint8 = 38
	// SetAppTakeoverAddresses is the takeover that sets the abandoned
	// generation's address aside for a third one.
	SetAppTakeoverAddresses uint8 = 43
	// SetAppAbandonedFence is the address release of a removed server's
	// closed Task that commits the fence before the release.
	SetAppAbandonedFence uint8 = 49
	// SetAppPruneRemoved is the deploy that stops what it prunes after the
	// rest is in place.
	SetAppPruneRemoved uint8 = 39
	// SetAppReplicaGone is the deploy that removes the Tasks a service no
	// longer has a server or ordinal for.
	SetAppReplicaGone uint8 = 65
	// SetAppStartTries is the hand-over event of a container that did not
	// stay up after the engine stopped it, and its tries in the host report.
	SetAppStartTries uint8 = 64
	// SetAppRouteRequests is the `requests` of an app ingress line, stored
	// as written and applied by the listener.
	SetAppRouteRequests uint8 = 59
	// SetAppIngressReplicaSet is the app ingress step whose followed Tasks of
	// a service it keeps (a replica more or less) move while its native stays.
	SetAppIngressReplicaSet uint8 = 53
	// SetAppIngressErrorRules is the `errors` of an app ingress line.
	SetAppIngressErrorRules uint8 = 62
	// SetAppCDCarriedPlan is a CD app's plan made with what the app's running
	// plan recorded.
	SetAppCDCarriedPlan uint8 = 71
	// SetAppIngressDefaultsKept is the raised node limit of
	// SetAppIngressDefaults surviving a change of the quotas.
	SetAppIngressDefaultsKept uint8 = 73
	// SetAppTenantFinishBooks is a finish-tenant-retirement entry that may
	// clear the books' records of the tenant.
	SetAppTenantFinishBooks uint8 = 80
	// SetAppVerifyingTakeover is the deploy that replaces one waiting for
	// health for ever.
	SetAppVerifyingTakeover uint8 = 55
	// SetStorageBackupStores is the backup-stores book (control/
	// backup-stores) and a Volume backup's chosen store.
	SetStorageBackupStores uint8 = 1
	// SetStorageVolumeRegisterPaths is a register-fixed-volume whose path is
	// relative to the registering tenant's directory under the storage root.
	SetStorageVolumeRegisterPaths uint8 = 2
	// SetStorageDiskNames is a storage root or a node-path backup store
	// declared as "<disk>:/path" (a managed disk or bundle by name).
	SetStorageDiskNames uint8 = 3
	// SetDNSRecords is the dns-records book (control/dns-records) and the
	// domain generation (tree.Point.Since) it binds to.
	SetDNSRecords uint8 = 1
	// SetMemberAbortJoin is abort-node-join of a learner whose entry is not
	// the directory's latest change.
	SetMemberAbortJoin uint8 = 1
	// SetMemberVPSFailDelete is a failed VPS create the leader deletes by
	// itself.
	SetMemberVPSFailDelete uint8 = 2
	// SetMemberNodeShellReadyOnChange is the node shell readiness report the
	// owner writes only when it changed (control/node-shell).
	SetMemberNodeShellReadyOnChange uint8 = 3
	// SetMemberNodeShellActivityMemory is the node shell activity the owner
	// keeps in the leader's memory instead of Raft.
	SetMemberNodeShellActivityMemory uint8 = 4
	// SetMemberIngressLiveBackends is the live ingress backend pool: Raft keeps
	// only the generation order, the nodes report the backends.
	SetMemberIngressLiveBackends uint8 = 6
	// SetMemberNodeShellLive is the node shell session record kept on the
	// owner node (node-local), not in the cluster state.
	SetMemberNodeShellLive uint8 = 7
	// SetMemberLiveHolds is the live hold table (internal/live): who holds
	// a binding, volume or address, kept on every voter, not in Raft.
	SetMemberLiveHolds uint8 = 5
	// SetMemberIngressBackendGrant is the ingress backend grant: a gateway
	// node reaches the backends of the app slots it is placed for through an
	// SFCP stream the task's node opens (purpose 28), without joining the
	// app network.
	SetMemberIngressBackendGrant uint8 = 8
	// SetMemberDNSShortName is the managed DNS answer for a name that is
	// relative to the asking app: the cluster answers what it can (the app's
	// own names, then the zone's) before anything goes to an upstream.
	SetMemberDNSShortName uint8 = 9
	// SetMemberIngressDomainCert is the registered domain's own certificate:
	// a gateway node may hold the key of a certificate for a registered
	// domain's apex that has no route, and answers its handshake with it.
	SetMemberIngressDomainCert uint8 = 10
	// SetMemberNodeDirs is the read only directory listing of a node
	// (SFCP purpose 42) behind the web's folder picker.
	SetMemberNodeDirs uint8 = 11
	// SetMemberSealExport is the administrator's read only call that returns
	// secret values and certificate keys sealed to a recipient public key, so
	// the 0.2 export can take them without the old master key leaving.
	SetMemberSealExport uint8 = 12
	// SetMemberExportable is the cluster setting that lets the export calls
	// (seal-export, snapshot-export) answer at all: off unless an
	// administrator turned it on with set-exportable.
	SetMemberExportable uint8 = 13
	// SetMemberVPSCreateTimeout is the cluster setting of how long a VPS
	// create may take.
	SetMemberVPSCreateTimeout uint8 = 16
	// SetMemberWebDaemon is sfcd's side of the web daemon: its lease, the
	// report of it and the "received" mark (web-handover-taken).
	SetMemberWebDaemon uint8 = 17
	// SetMemberNodePause is a node's pause mark in the member directory
	// (pause-node, resume-node and the node's own lift).
	SetMemberNodePause uint8 = 23
	// SetMemberIngressList is the read of up to 32 ingress mappings in one
	// answer (ingress-list), with each owner server asked once.
	SetMemberIngressList uint8 = 14
	// SetMemberHealthList is the reads of many nodes' down backends
	// (ingress-health-list) and drains (node-drains) in one call each.
	SetMemberHealthList uint8 = 15
	// SetMemberIngressSharedStreams is backend connections carried over a few
	// shared streams per node pair.
	SetMemberIngressSharedStreams uint8 = 24
	// SetMemberIngressMultiPath is backend connections of one node pair
	// carried over a relay beside the direct path.
	SetMemberIngressMultiPath uint8 = 28
	// SetMemberProviderKeyCarrier announces that a server lends a provider
	// key to the person who asked (a carried loan). No verdict and no stored
	// format: the web only asks that way once every voter has it.
	SetMemberProviderKeyCarrier uint8 = 29
	// SetMemberVPNKeys is the VPN access keys of an account (add-vpn-key,
	// delete-vpn-key). Not announced until the VPN seats are in.
	SetMemberVPNKeys uint8 = 32
	// SetMemberVirtualApps is the virtual app and VPN address books. Not
	// announced until the VPN seats are in.
	SetMemberVirtualApps uint8 = 33
	// SetMemberBackendReportSync is the live backend report channel with
	// answers (SFCP purpose 43): the owner sends one backend or its whole
	// set, the gateway answers each item and says what it holds.
	SetMemberBackendReportSync uint8 = 26
	// SetMemberNodeEngine is the read of a node's container engine (SFCP
	// purpose 50).
	SetMemberNodeEngine uint8 = 30
	// SetMemberNodeEngineChange is the change of a node's engine settings and
	// its restart, asked of the node itself.
	SetMemberNodeEngineChange uint8 = 31
	// SetMemberImageProgress is how far an image pull is, in the node
	// report.
	SetMemberImageProgress uint8 = 34
)

var groupNames = map[uint8]string{
	GroupNetwork:     "network",
	GroupIngress:     "ingress",
	GroupCertificate: "certificate",
	GroupAccount:     "account",
	GroupState:       "state",
	GroupImage:       "image",
	GroupApp:         "app",
	GroupStorage:     "storage",
	GroupDNS:         "dns",
	GroupMember:      "member",
}

var setNames = map[[2]uint8]string{
	{GroupNetwork, SetNetworkTransit}:               "transit",
	{GroupNetwork, SetNetworkRotatedClosure}:        "rotated-closure",
	{GroupNetwork, SetNetworkDrainedTunnels}:        "drained-tunnels",
	{GroupNetwork, SetNetworkLeaveDNS}:              "leave-dns",
	{GroupNetwork, SetNetworkLeaveDNSApplied}:       "leave-dns-applied",
	{GroupIngress, SetIngressTree}:                  "tree",
	{GroupCertificate, SetCertificateStore}:         "store",
	{GroupAccount, SetAccountCredentialRevisions}:   "credential-revisions",
	{GroupAccount, SetAccountSessionRenew}:          "session-renew",
	{GroupAccount, SetAccountCompatCredentials}:     "compat-credentials",
	{GroupState, SetStateLedgerRotation}:            "ledger-rotation",
	{GroupState, SetStateTombstonePurge}:            "tombstone-purge",
	{GroupState, SetStateLedgerRelease}:             "ledger-release",
	{GroupState, SetStateRefusalCodes}:              "refusal-codes",
	{GroupAccount, SetAccountRecoveryCards}:         "recovery-cards",
	{GroupAccount, SetAccountDelete}:                "delete",
	{GroupAccount, SetAccountSelfPassword}:          "self-password",
	{GroupAccount, SetAccountCompatFederation}:      "compat-federation",
	{GroupImage, SetImageTrustPrefix}:               "trust-prefix",
	{GroupApp, SetAppTaskImageDigest}:               "task-image-digest",
	{GroupApp, SetAppTaskEngineRestart}:             "task-engine-restart",
	{GroupApp, SetAppIngressDomainPermit}:           "ingress-domain-permit",
	{GroupApp, SetAppWorkloadMemoryBudget}:          "workload-memory-budget",
	{GroupApp, SetAppIngressGatewayGrant}:           "ingress-gateway-grant",
	{GroupApp, SetAppNetworkRefOwnShare}:            "network-ref-own-share",
	{GroupApp, SetAppGatewayStepNode}:               "app-gateway-step-node",
	{GroupApp, SetAppDelete}:                        "app-delete",
	{GroupApp, SetAppGatewayApproval}:               "app-gateway-approval",
	{GroupApp, SetAppGatewayBackendGrant}:           "app-gateway-backend-grant",
	{GroupApp, SetAppGatewayConsumer}:               "app-gateway-consumer",
	{GroupApp, SetAppReplaceAll}:                    "app-replace-all",
	{GroupApp, SetAppFollowedAbsent}:                "app-followed-absent",
	{GroupApp, SetAppInputsCarry}:                   "app-inputs-carry",
	{GroupApp, SetAppBindingNeeds}:                  "app-binding-needs",
	{GroupApp, SetAppIngressDefaults}:               "app-ingress-defaults",
	{GroupApp, SetAppIngressRouteSet}:               "app-ingress-route-set",
	{GroupApp, SetAppIngressServiceSet}:             "app-ingress-service-set",
	{GroupApp, SetAppSurgeLateReport}:               "app-surge-late-report",
	{GroupApp, SetAppIngressLineClose}:              "app-ingress-line-close",
	{GroupApp, SetAppTagHoldPlan}:                   "app-tag-hold-plan",
	{GroupApp, SetAppHeldReplan}:                    "app-held-replan",
	{GroupApp, SetAppSurgeDown}:                     "app-surge-down",
	{GroupApp, SetAppDeploymentTakeover}:            "app-deploy-takeover",
	{GroupApp, SetAppFailedBase}:                    "app-failed-base",
	{GroupApp, SetAppSurgeNeeds}:                    "app-surge-needs",
	{GroupApp, SetAppWaveSplit}:                     "app-wave-split",
	{GroupApp, SetAppWaveSplitAdded}:                "app-wave-split-added",
	{GroupApp, SetAppVolumeWait}:                    "app-volume-wait",
	{GroupApp, SetAppRegistryServerID}:              "app-registry-server-id",
	{GroupApp, SetAppSurgeIngress}:                  "app-surge-ingress",
	{GroupApp, SetAppReplicaServerID}:               "app-replica-server-id",
	{GroupApp, SetAppOneShotEdge}:                   "app-oneshot-edge",
	{GroupApp, SetAppDownRemoved}:                   "app-down-removed",
	{GroupApp, SetAppTakeoverAddresses}:             "app-takeover-addresses",
	{GroupApp, SetAppStartTries}:                    "app-start-tries",
	{GroupApp, SetAppAbandonedFence}:                "app-abandoned-fence",
	{GroupApp, SetAppIngressReplicaSet}:             "app-ingress-replica-set",
	{GroupApp, SetAppVerifyingTakeover}:             "app-verifying-takeover",
	{GroupApp, SetAppTaskStart}:                     "app-task-start",
	{GroupApp, SetAppKeptTaskStart}:                 "app-kept-task-start",
	{GroupApp, SetAppPruneRemoved}:                  "app-prune-removed",
	{GroupApp, SetAppReplicaGone}:                   "app-replica-gone",
	{GroupApp, SetAppWaitFor}:                       "app-wait-for",
	{GroupApp, SetAppExitCheck}:                     "app-exit-check",
	{GroupApp, SetAppPauseWait}:                     "app-pause-wait",
	{GroupApp, SetAppSurgeDependents}:               "app-surge-dependents",
	{GroupApp, SetAppTenantNameReuse}:               "tenant-name-reuse",
	{GroupApp, SetAppDeletedNameReuse}:              "deleted-name-reuse",
	{GroupApp, SetAppSurgeNewListener}:              "app-surge-new-listener",
	{GroupApp, SetAppHeldListenerDrain}:             "app-held-gateway-report",
	{GroupApp, SetAppSurgeReplan}:                   "app-surge-replan",
	{GroupApp, SetAppTakeoverInputs}:                "app-takeover-inputs",
	{GroupApp, SetAppSecretScopePins}:               "app-secret-scope-pins",
	{GroupApp, SetAppTakeoverSources}:               "app-takeover-sources",
	{GroupApp, SetAppFolderBuild}:                   "app-folder-build",
	{GroupApp, SetAppOneShotWave}:                   "app-one-shot-wave",
	{GroupApp, SetAppImageFirst}:                    "app-image-first",
	{GroupApp, SetAppRetiredBackendReport}:          "app-retired-backend-report",
	{GroupApp, SetAppLostListener}:                  "app-lost-listener",
	{GroupApp, SetAppMaintenance}:                   "app-maintenance",
	{GroupApp, SetAppStandaloneAgain}:               "app-standalone-again",
	{GroupApp, SetAppRouteRequests}:                 "app-route-requests",
	{GroupApp, SetAppIngressErrorRules}:             "app-error-rules",
	{GroupApp, SetAppCDCarriedPlan}:                 "app-cd-carried-plan",
	{GroupApp, SetAppIngressDefaultsKept}:           "app-ingress-defaults-kept",
	{GroupApp, SetAppTenantFinishBooks}:             "tenant-finish-books",
	{GroupApp, SetAppNodeMemoryOverrides}:           "node-memory-overrides",
	{GroupApp, SetAppCarriedRelease}:                "carried-release",
	{GroupApp, SetAppIngressSharedRuntime}:          "ingress-shared-runtime",
	{GroupApp, SetAppObservationFacts}:              "observation-facts",
	{GroupStorage, SetStorageBackupStores}:          "backup-stores",
	{GroupStorage, SetStorageVolumeRegisterPaths}:   "volume-register-paths",
	{GroupStorage, SetStorageDiskNames}:             "storage-disk-names",
	{GroupDNS, SetDNSRecords}:                       "records",
	{GroupMember, SetMemberAbortJoin}:               "abort-join",
	{GroupMember, SetMemberLiveHolds}:               "live-holds",
	{GroupMember, SetMemberNodeShellActivityMemory}: "node-shell-activity-memory",
	{GroupMember, SetMemberIngressLiveBackends}:     "ingress-live-backends",
	{GroupMember, SetMemberDNSShortName}:            "dns-short-name",
	{GroupMember, SetMemberIngressBackendGrant}:     "ingress-backend-grant",
	{GroupMember, SetMemberIngressDomainCert}:       "ingress-domain-cert",
	{GroupMember, SetMemberNodeDirs}:                "node-dirs",
	{GroupMember, SetMemberNodeShellLive}:           "node-shell-live",
	{GroupMember, SetMemberNodeShellReadyOnChange}:  "node-shell-ready-on-change",
	{GroupMember, SetMemberSealExport}:              "seal-export",
	{GroupMember, SetMemberExportable}:              "exportable",
	{GroupMember, SetMemberVPSCreateTimeout}:        "vps-create-timeout",
	{GroupMember, SetMemberNodePause}:               "node-pause",
	{GroupMember, SetMemberWebDaemon}:               "web-daemon",
	{GroupMember, SetMemberIngressList}:             "ingress-list",
	{GroupMember, SetMemberHealthList}:              "health-list",
	{GroupMember, SetMemberIngressSharedStreams}:    "ingress-shared-streams",
	{GroupMember, SetMemberIngressMultiPath}:        "ingress-multi-path",
	{GroupMember, SetMemberProviderKeyCarrier}:      "provider-key-carrier",
	{GroupMember, SetMemberVPNKeys}:                 "vpn-keys",
	{GroupMember, SetMemberVirtualApps}:             "virtual-apps",
	{GroupMember, SetMemberBackendReportSync}:       "backend-report-sync",
	{GroupMember, SetMemberNodeEngine}:              "node-engine",
	{GroupMember, SetMemberNodeEngineChange}:        "node-engine-change",
	{GroupMember, SetMemberImageProgress}:           "image-progress",
	{GroupMember, SetMemberVPSFailDelete}:           "vps-fail-delete",
}

// The major-0 feature table.
//
// 0.1.0 baseline (Jay 2026-12-01 16:12–16:14 KST): every set defined
// before 0.1.0 except network-transit is declared v1, whatever versions it
// went through while being developed, and v1 is the baseline: a 0.1.0 build
// always has it, never names it on a Raft entry (Command.Features) and
// never refuses an entry or a member for it. The sets stay in the table and
// in Own so a later version has its lower versions. Within a minor a set
// keeps its version; what a build adds is the next minor's preview
// (<set>-v2-preview), which becomes v2 in that minor (Baseline,
// devel/design/upgrades.md 3-1).
var (
	// NetworkTransitV1: transit sessions through another member (SFCP
	// purpose 25, Observation kind 21; devel/design/sfcp-transit.md).
	// Transit permit changes name it (control). Not baseline.
	NetworkTransitV1 = Feature{GroupNetwork, SetNetworkTransit, 1, ""}
	// NetworkRotatedClosureV1: a network leave whose closure an earlier key
	// of the server signed (node rotate-key).
	NetworkRotatedClosureV1 = Feature{GroupNetwork, SetNetworkRotatedClosure, 1, ""}
	// NetworkDrainedTunnelsV1: system network route rewrites keep a
	// draining member drained (Report.KeepDrain).
	NetworkDrainedTunnelsV1 = Feature{GroupNetwork, SetNetworkDrainedTunnels, 1, ""}
	// NetworkLeaveDNSV1: a managed DNS view leaves a draining member out, so
	// the others keep serving and the leave can finish. Not baseline.
	NetworkLeaveDNSV1 = Feature{GroupNetwork, SetNetworkLeaveDNS, 1, ""}
	// NetworkLeaveDNSAppliedV1: a DNS instance owner that applied a view
	// without a leaving member reports it, and the instance stops covering
	// that member, so the member can leave. Not baseline.
	NetworkLeaveDNSAppliedV1 = Feature{GroupNetwork, SetNetworkLeaveDNSApplied, 1, ""}
	// IngressTreeV1 is the 0.1.0 ingress tree, minimal-errors-set, the
	// @seafield error target, host blocks on tree hosts and the reserved
	// /.seafield path included.
	IngressTreeV1 = Feature{GroupIngress, SetIngressTree, 1, ""}
	// AppIngressSharedRuntimeV1: an app ingress whose only change is its
	// shared gateway listeners is a RuntimeUpdate (the runtime spec never
	// reads Listeners; 0.1.0 planned Replace in the diff and refused the
	// deploy with TRANSITION_REQUIRED). Not baseline.
	AppIngressSharedRuntimeV1 = Feature{GroupApp, SetAppIngressSharedRuntime, 1, ""}
	// AppObservationFactsV1: once the leader commits the activation, every
	// execution begun after it takes owner observations in the fact-only form
	// (Observation.Facts). An older build cannot read such a log.
	AppObservationFactsV1 = Feature{GroupApp, SetAppObservationFacts, 1, ""}
	// CertificateStoreV1 is the 0.1.0 certificate store, delete-certificate
	// Unlink included.
	CertificateStoreV1 = Feature{GroupCertificate, SetCertificateStore, 1, ""}
	// AccountCredentialRevisionsV1: Credential.Revision, User.AuthRevision
	// and Session.CredentialRevision, so changing one credential ends only
	// its own sessions.
	AccountCredentialRevisionsV1 = Feature{GroupAccount, SetAccountCredentialRevisions, 1, ""}
	// AccountSessionRenewV1: login Lifetime, Session.AuthAt and
	// CredentialExpiresAt, the session-renew method and stream frame.
	AccountSessionRenewV1 = Feature{GroupAccount, SetAccountSessionRenew, 1, ""}
	// AccountCompatCredentialsV1: compat passwords, the access policy,
	// bearer and pair compat tokens, refresh rotation and access JWTs.
	AccountCompatCredentialsV1 = Feature{GroupAccount, SetAccountCompatCredentials, 1, ""}
	// StateLedgerRotationV1: rotate-ledger's quiescence check ignores
	// control/features-used, the state machine's own record.
	StateLedgerRotationV1 = Feature{GroupState, SetStateLedgerRotation, 1, ""}
	// StateTombstonePurgeV1: a deleted checkpoint blob part still becomes a
	// tombstone; with this feature a module patch may remove an existing part
	// tombstone, and the leader purges them in batches (state.PartKey names
	// the keys, control.tombstonePurgeV1Roots the frozen set of books).
	StateTombstonePurgeV1 = Feature{GroupState, SetStateTombstonePurge, 1, ""}
	// StateLedgerReleaseV1: a user operation may name up to 32 of its own
	// settled requests; their receipts leave the 256-entry ledger and stay as
	// tombstones (a replay is still refused as a duplicate) until the epoch
	// rotates.
	StateLedgerReleaseV1 = Feature{GroupState, SetStateLedgerRelease, 1, ""}
	// StateRefusalCodesV1: once an applied entry used it, a NotMet receipt
	// carries the closed code of the refusal.
	StateRefusalCodesV1 = Feature{GroupState, SetStateRefusalCodes, 1, ""}
	// AccountRecoveryCardsV1: recovery cards (Credential Method
	// recovery-card, Credential.Recovery, User.RecoveryRequest).
	AccountRecoveryCardsV1 = Feature{GroupAccount, SetAccountRecoveryCards, 1, ""}
	// AccountDeleteV1: delete-user and account ID tombstones.
	AccountDeleteV1 = Feature{GroupAccount, SetAccountDelete, 1, ""}
	// AccountSelfPasswordV1: an account sets or changes its own password
	// (proved by a fresh signature of its key, or by its current password),
	// and an administrator replaces an account's enabled password in one
	// entry; the old password is turned off. Not baseline.
	AccountSelfPasswordV1 = Feature{GroupAccount, SetAccountSelfPassword, 1, ""}
	// AccountCompatFederationV1: compat-federation credentials (an outside
	// issuer's JWT exchanged for an access JWT) and their key changes.
	AccountCompatFederationV1 = Feature{GroupAccount, SetAccountCompatFederation, 1, ""}
	// ImageTrustPrefixV1: a tenant trust rule may be a path prefix
	// (REGISTRY/PREFIX/**, access.TrustPrefix).
	ImageTrustPrefixV1 = Feature{GroupImage, SetImageTrustPrefix, 1, ""}
	// AppTaskImageDigestV1: task observations carry the image digest, and a
	// deploy re-creates the kept Tasks whose tag moved.
	AppTaskImageDigestV1 = Feature{GroupApp, SetAppTaskImageDigest, 1, ""}
	// AppWorkloadMemoryBudgetV1: a node keeps a system reserve out of the
	// RAM workloads may reserve, runs each workload with a soft memory
	// limit and a swap allowance of a quarter of its limit, and the planner
	// counts memory and swap separately. Not baseline.
	AppWorkloadMemoryBudgetV1 = Feature{GroupApp, SetAppWorkloadMemoryBudget, 1, ""}
	// AppNodeMemoryOverridesV1: a node's hardware row also carries its
	// system reserve and workload swap budget when node.yaml sets them, and
	// the planner and the node both derive the budget from the row. Not
	// baseline.
	AppNodeMemoryOverridesV1 = Feature{GroupApp, SetAppNodeMemoryOverrides, 1, ""}
	// AppIngressGatewayGrantV1: an app node used only as an ingress gateway
	// takes no network step in the plan (it reaches the backends through the
	// backend grant, MemberIngressBackendGrantV1). Not baseline.
	AppIngressGatewayGrantV1 = Feature{GroupApp, SetAppIngressGatewayGrant, 1, ""}
	// AppNetworkRefOwnShareV1: the plan compares an app's network reference
	// by the owner's own share (its Bridge and its TUN identity), so another
	// member joining or leaving the network replaces no Task. Not baseline.
	AppNetworkRefOwnShareV1 = Feature{GroupApp, SetAppNetworkRefOwnShare, 1, ""}
	// AppGatewayStepNodeV1: the progress, approval, drain and move paths judge
	// a gateway-only step (an ingress-only node outside the tenant's nodes) by
	// the plan's StepNode, as begin-app does, so a deploy to such a node
	// completes. Not baseline.
	AppGatewayStepNodeV1 = Feature{GroupApp, SetAppGatewayStepNode, 1, ""}
	// AppDeleteV1: the delete-app action removes the record of an app that is
	// down, has no open work and owns no volume. Not baseline.
	AppDeleteV1 = Feature{GroupApp, SetAppDelete, 1, ""}
	// AppGatewayApprovalV1: the Group approval planning of a deploy whose
	// plan records the gateway verdicts recompiles that plan with them (it
	// recompiled with none, so a gateway-only node was refused). Not baseline.
	AppGatewayApprovalV1 = Feature{GroupApp, SetAppGatewayApproval, 1, ""}
	// AppGatewayBackendGrantV1: the ingress goal of an app node used only as a
	// gateway resolves its backends without a network reference or tunnel on
	// that node (they are reached through the task node's grant), and that
	// node serves them through grant instances. Not baseline.
	AppGatewayBackendGrantV1 = Feature{GroupApp, SetAppGatewayBackendGrant, 1, ""}
	// AppGatewayConsumerV1: once an applied entry carries it (the state's
	// features-used record holds it from then on), a granted ingress backend
	// on another node adds no network consumer demand to the cluster's
	// admission (native and binding permits, route changes, volume-ready,
	// managed task DNS, moves). Entries before it keep the old verdict.
	// Not baseline.
	AppGatewayConsumerV1 = Feature{GroupApp, SetAppGatewayConsumer, 1, ""}
	// AppFollowedAbsentV1: once an applied entry carries it (the state's
	// features-used record holds it from then on), a followed singleton Task
	// whose goal is gone adds no network consumer demand and no refusal to the
	// cluster's admission, so the kept listeners and DNS of a whole replacement
	// are admitted while the Task's address is released. Entries before it keep
	// the old verdict. Not baseline.
	AppFollowedAbsentV1 = Feature{GroupApp, SetAppFollowedAbsent, 1, ""}
	// AppInputsCarryV1: once an applied entry carries it (the state's
	// features-used record holds it from then on), an inputs stage updated in
	// place (same generation, a newer revision: a trust or secret change) is
	// accepted while the Task's binding source still names its older revision,
	// bind-inputs moves that source to the new inputs revision, and a report
	// ledger at its limit drops its refused receipts, oldest first, so refused
	// reports cannot block their actor forever. Entries before it keep the old
	// verdict. Not baseline.
	AppInputsCarryV1 = Feature{GroupApp, SetAppInputsCarry, 1, ""}
	// AppBindingNeedsV1: a begin-app entry that names it plans a Task as
	// Replace (a new generation) when its live binding's needs differ from the
	// needs the new plan reserves, although its goal is kept (or only updated
	// in place). The diff gives the same verdict. Entries before it keep the
	// old verdict. Not baseline.
	AppBindingNeedsV1 = Feature{GroupApp, SetAppBindingNeeds, 1, ""}
	// AppIngressDefaultsV1: a begin-app entry that names it plans the ingress
	// of an app file with 256 concurrent requests and 1024 connections as its
	// starting limits (before the tenant's ingress limit lowers them), not 64
	// and 256. Entries before it keep the old Spec. Not baseline.
	AppIngressDefaultsV1 = Feature{GroupApp, SetAppIngressDefaults, 1, ""}
	// AppIngressRouteSetV1: a begin-app entry that names it plans an ingress
	// whose routes were added, removed or reordered, with every backend
	// service the ingress already follows unchanged, as a RuntimeUpdate of the
	// same native ingress, not a Replace. The diff gives the same verdict.
	// Entries before it keep the old verdict. Not baseline.
	AppIngressRouteSetV1 = Feature{GroupApp, SetAppIngressRouteSet, 1, ""}
	// AppIngressServiceSetV1: with AppIngressRouteSetV1, a begin-app entry
	// that names it plans an ingress that reaches services it did not (or no
	// longer reaches services it did), every service it keeps unchanged, as a
	// RuntimeUpdate of the same native ingress: the native carries on under
	// the ID it was admitted with and a service joins or drains out while the
	// others serve. The diff gives the same verdict. Entries before it keep
	// the old verdict. Not baseline.
	AppIngressServiceSetV1 = Feature{GroupApp, SetAppIngressServiceSet, 1, ""}
	// AppSurgeLateReportV1: a retire-finish report that names it finishes a
	// surge wave whose new generation already took over the claim of its
	// closed original. Entries before it keep the old refusal. Not baseline.
	AppSurgeLateReportV1 = Feature{GroupApp, SetAppSurgeLateReport, 1, ""}
	// AppIngressLineCloseV1: a begin-app entry that names it removes the
	// ingress of a node whose lines all left the file, without prune: its
	// Auto slots leave the tree and the gateway stops serving it before the
	// native goes. Containers, networks and volumes keep the prune rule.
	// Entries before it keep the ingress (KeepOrphan). Not baseline.
	AppIngressLineCloseV1 = Feature{GroupApp, SetAppIngressLineClose, 1, ""}
	// AppTagHoldPlanV1: a resolve-images entry that names it lets a deploy
	// that held for its tags go on with the replacement waves Begin planned.
	// Entries before it drop the waves unless a tag moved. Not baseline.
	AppTagHoldPlanV1 = Feature{GroupApp, SetAppTagHoldPlan, 1, ""}
	// AppHeldReplanV1: a resolve-images entry that names it takes a held
	// deploy out of its hold: planned again against the current state, or
	// ended as failed with the deploy before it left active.
	AppHeldReplanV1 = Feature{GroupApp, SetAppHeldReplan, 1, ""}
	// AppSurgeDownV1: a down-app entry that names it closes a surge's
	// original on its owner's Gone and then the new generation by drain,
	// proof and delete. Without it the drain of such a key is refused and
	// the down never finishes; the same down sent again with it finishes.
	// Not baseline.
	AppSurgeDownV1 = Feature{GroupApp, SetAppSurgeDown, 1, ""}
	// AppDeploymentTakeoverV1: a begin-app entry that names it may replace a
	// rollout that is still surging its first wave with no command of unknown
	// result, when its input differs; the node's abandoned-gone report names
	// it too. Entries before it keep ORIGINAL_OPERATION_PENDING. Not baseline.
	AppDeploymentTakeoverV1 = Feature{GroupApp, SetAppDeploymentTakeover, 1, ""}
	// AppFailedBaseV1: a begin-app or resolve-images entry that names it lets
	// a deploy after a failed one replace a Task whose step the failed one
	// never applied; its claim is the record of what runs. Without it the
	// rollout is refused: a deploy held for its tags stays held. Not baseline.
	AppFailedBaseV1 = Feature{GroupApp, SetAppFailedBase, 1, ""}
	// AppSurgeNeedsV1: a begin-app entry that names it lets a surge wave run
	// the steps the deploy adds that its Tasks depend on (a new service or
	// network), next to the originals. Without it such a deploy waits for
	// good. Not baseline.
	AppSurgeNeedsV1 = Feature{GroupApp, SetAppSurgeNeeds, 1, ""}
	// AppSurgeIngressV1: a begin-app entry that names it keeps the committed
	// listener reporting and permitted while its changed step waits for a
	// surge wave.
	AppSurgeIngressV1 = Feature{GroupApp, SetAppSurgeIngress, 1, ""}
	// AppWaveSplitV1: a begin-app entry that names it lets the plan give a
	// node two waves, one that surges and one that stops first, so a Task that
	// mounts a Volume does not stop the others of its node. Not baseline.
	AppWaveSplitV1 = Feature{GroupApp, SetAppWaveSplit, 1, ""}
	// AppWaveSplitAddedV1: a begin-app entry that names it beside
	// app-wave-split splits a node's wave also when the deploy adds a Task
	// there, unless a Task of the first wave waits for it. Not baseline.
	AppWaveSplitAddedV1 = Feature{GroupApp, SetAppWaveSplitAdded, 1, ""}
	// AppVolumeWaitV1: every server reads Host.VolumeWaits in a report, so
	// servers send it.
	AppVolumeWaitV1 = Feature{GroupApp, SetAppVolumeWait, 1, ""}
	// AppOneShotEdgeV1: a begin-app entry that names it takes a completed edge
	// between two Tasks as the order of the dependent's start only: a replaced
	// run-once Task leaves the Task that waited for it running, and its node's
	// wave goes before that Task's. Without it the dependent is replaced too,
	// and across nodes the deploy is refused. Not baseline.
	AppOneShotEdgeV1 = Feature{GroupApp, SetAppOneShotEdge, 1, ""}
	// AppPruneRemovedV1: a begin-app entry that names it stops what its prune
	// removes in a wave of its own, after the rest of the deploy is in place,
	// also when the prune is the only change. Without it a prune that is the
	// only change is refused. Not baseline.
	AppPruneRemovedV1 = Feature{GroupApp, SetAppPruneRemoved, 1, ""}
	// AppReplicaGoneV1: a begin-app entry that names it removes, after the new
	// Tasks serve, the Task of a service in the file that no server or ordinal
	// of the file stands for. Without it the Task keeps running. Not baseline.
	AppReplicaGoneV1 = Feature{GroupApp, SetAppReplicaGone, 1, ""}
	// AppRegistryServerIDV1: a put-registry entry that names it takes a
	// server id that starts with a digit. Without it the registry is refused
	// there, as builds before it refuse it. Not baseline.
	AppRegistryServerIDV1 = Feature{GroupApp, SetAppRegistryServerID, 1, ""}
	// AppReplicaServerIDV1: once an applied begin-app entry named it, a
	// managed DNS takes the names of a replica (x-sfc.nodes) on a server whose
	// id starts with a digit. Without it such a Task is refused, as builds
	// before it refuse it. Not baseline.
	AppReplicaServerIDV1 = Feature{GroupApp, SetAppReplicaServerID, 1, ""}
	// AppDownRemovedV1: a release-inputs report that names it may come for a
	// Task that is not in the app's current execution; it carries no stage
	// digest and the app revision decides. Not baseline.
	AppDownRemovedV1 = Feature{GroupApp, SetAppDownRemoved, 1, ""}
	// AppTakeoverAddressesV1: a begin-app entry that names it starts a
	// deploy whose takeover may set the abandoned generation's address
	// aside (network.Book.SetAside), so that the new one gets an address while
	// the old one still serves. Without it that write is refused and the
	// deploy fails. Not baseline.
	AppTakeoverAddressesV1 = Feature{GroupApp, SetAppTakeoverAddresses, 1, ""}
	// AppStartTriesV1: the task-start-gave-up event and the start tries of
	// a host report. An older sfcd refuses a whole event batch or report
	// that carries them. Not baseline.
	AppStartTriesV1 = Feature{GroupApp, SetAppStartTries, 1, ""}
	// AppAbandonedFenceV1: a retire-addresses "abandon" report that names it
	// commits the fence alone while a DNS of a server still in the cluster is
	// open, and releases on a later report. Without it the report is refused
	// whole, and nothing ever tells that DNS to close. Not baseline.
	AppAbandonedFenceV1 = Feature{GroupApp, SetAppAbandonedFence, 1, ""}
	// AppIngressReplicaSetV1: a begin-app entry that names it lets an ingress
	// step follow another set of Tasks of a service it keeps with the same
	// native. It needs AppIngressServiceSetV1.
	AppIngressReplicaSetV1 = Feature{GroupApp, SetAppIngressReplicaSet, 1, ""}
	// AppVerifyingTakeoverV1: a begin-app entry that names it lets a deploy of
	// a changed file replace one that has every result, replaces nothing and
	// has not completed.
	AppVerifyingTakeoverV1 = Feature{GroupApp, SetAppVerifyingTakeover, 1, ""}
	// AppTaskStartV1: an observe report that names it records an app Task
	// whose container was started again after the engine stopped it.
	AppTaskStartV1 = Feature{GroupApp, SetAppTaskStart, 1, ""}
	// AppKeptTaskStartV1: an app-task-policy report or restart-task entry
	// that names it judges a container a later deploy kept by the
	// observations of that deploy. Without it the claim's own observation,
	// which ends at that deploy, decides. Not baseline.
	AppKeptTaskStartV1 = Feature{GroupApp, SetAppKeptTaskStart, 1, ""}
	// AppWaitForV1: a plan may carry x-sfc.wait_for, so a begin-app entry
	// that names it compiles such a file. Without it the file is refused.
	// Not baseline.
	AppWaitForV1 = Feature{GroupApp, SetAppWaitFor, 1, ""}
	// AppExitCheckV1: a plan may carry a lifecycle check of phase exit, so
	// a begin-app entry that names it compiles such a file. Without it the
	// file is refused. Not baseline.
	AppExitCheckV1 = Feature{GroupApp, SetAppExitCheck, 1, ""}
	// AppPauseWaitV1: a begin-app entry that names it compiles its plan
	// without a node pause as a refusal; the deploy waits for the server.
	AppPauseWaitV1 = Feature{GroupApp, SetAppPauseWait, 1, ""}
	// AppSurgeDependentsV1: a begin-app entry that names it compiles a plan
	// that gives unchanged dependents addresses of their own. Not baseline.
	AppSurgeDependentsV1 = Feature{GroupApp, SetAppSurgeDependents, 1, ""}
	// AppTenantNameReuseV1: a create-tenant entry that names it may replace
	// a deleted tenant's row. A cluster whose nodes all announce it lets a
	// deleted tenant's name be used again. Not baseline.
	AppTenantNameReuseV1 = Feature{GroupApp, SetAppTenantNameReuse, 1, ""}
	// AppDeletedNameReuseV1: an entry that names it may create over a
	// deleted registry or Volume. Not baseline.
	AppDeletedNameReuseV1 = Feature{GroupApp, SetAppDeletedNameReuse, 1, ""}
	// AppSurgeNewListenerV1: a begin-app entry that names it plans a surge
	// that stops its originals without a report from a listener the deploy
	// adds and sends only after them.
	AppSurgeNewListenerV1 = Feature{GroupApp, SetAppSurgeNewListener, 1, ""}
	// AppHeldListenerDrainV1: a begin-app entry that names it lets a listener
	// that waits for a later wave release the originals it has drained.
	AppHeldListenerDrainV1 = Feature{GroupApp, SetAppHeldListenerDrain, 1, ""}
	// AppSurgeReplanV1: a plan that replaces a Task whose goal is unchanged,
	// for a moved tag or a changed binding need, gives it its own addresses.
	AppSurgeReplanV1 = Feature{GroupApp, SetAppSurgeReplan, 1, ""}
	// AppTakeoverInputsV1: a begin-app entry that names it takes a deploy
	// over keeping the secrets and other private inputs of the containers it
	// keeps.
	AppTakeoverInputsV1 = Feature{GroupApp, SetAppTakeoverInputs, 1, ""}
	// AppSecretScopePinsV1: from the first begin-app entry that names it on, a
	// stored plan that uses a secret of the app's own scope is read by the ID
	// it was pinned to. Without it such a plan is refused. Not baseline.
	AppSecretScopePinsV1 = Feature{GroupApp, SetAppSecretScopePins, 1, ""}
	// AppTakeoverSourcesV1: a begin-app entry that names it takes a deploy
	// over keeping, for every running container, the record of the rollout
	// that made it, and says why when a record it needs is gone.
	AppTakeoverSourcesV1 = Feature{GroupApp, SetAppTakeoverSources, 1, ""}
	// AppFolderBuildV1: the folder transfer between nodes and a
	// publish-build-zip entry. Without it `sfcli build <folder>` is refused
	// and a ZIP is uploaded in chunks as before.
	AppFolderBuildV1 = Feature{GroupApp, SetAppFolderBuild, 1, ""}
	// AppOneShotWaveV1: an advance-wave entry that names it takes a Task other
	// services wait to complete as ready once it exited with 0. Without it
	// such a Task has to be healthy, which it never is after its exit, and the
	// wave never ends. Not baseline.
	AppOneShotWaveV1 = Feature{GroupApp, SetAppOneShotWave, 1, ""}
	// AppImageFirstV1: a begin-app entry that names it starts a wave which
	// stops containers first only when the wave's servers have its images.
	AppImageFirstV1 = Feature{GroupApp, SetAppImageFirst, 1, ""}
	// AppRetiredBackendReportV1: a retirement entry that names it takes the
	// generations no longer current out of stored listener observations.
	AppRetiredBackendReportV1 = Feature{GroupApp, SetAppRetiredBackendReport, 1, ""}
	// AppLostListenerV1: an app progress entry may record a listener as lost
	// with its removed node, so deploys and takedowns stop waiting for it.
	AppLostListenerV1 = Feature{GroupApp, SetAppLostListener, 1, ""}
	// AppMaintenanceV1: a tree change that sets or clears an app's
	// maintenance record.
	AppMaintenanceV1 = Feature{GroupApp, SetAppMaintenance, 1, ""}
	// AppStandaloneAgainV1: a standalone-policy report that names it judges a
	// container a later deploy kept by the observations of that deploy, and
	// plans a restart again after a canceled start. Not baseline.
	AppStandaloneAgainV1 = Feature{GroupApp, SetAppStandaloneAgain, 1, ""}
	// AppRouteRequestsV1: a begin-app entry that names it stores that a
	// line's `requests` was written; the listener then holds the line to it
	// and queues what is over it.
	AppRouteRequestsV1 = Feature{GroupApp, SetAppRouteRequests, 1, ""}
	// AppIngressErrorRulesV1: the gateways apply the `errors` rules an app's
	// ingress lines write.
	AppIngressErrorRulesV1 = Feature{GroupApp, SetAppIngressErrorRules, 1, ""}
	// AppCDCarriedPlanV1: an entry of a CD app that names it plans a new file
	// with what the running plan recorded, and continues a stopped sync with
	// what its own candidate recorded. Not baseline.
	AppCDCarriedPlanV1 = Feature{GroupApp, SetAppCDCarriedPlan, 1, ""}
	// AppIngressDefaultsKeptV1: once an applied entry named it, a server's
	// default node limit keeps the raised ingress budget of
	// AppIngressDefaultsV1 when reservations or other limits change.
	AppIngressDefaultsKeptV1 = Feature{GroupApp, SetAppIngressDefaultsKept, 1, ""}
	// AppTenantFinishBooksV1: a finish-tenant-retirement entry that names it
	// is admitted with the books it clears.
	AppTenantFinishBooksV1 = Feature{GroupApp, SetAppTenantFinishBooks, 1, ""}
	// AppReplaceAllV1: an app plan the user made with the replace-all request
	// is accepted, and a change whose stop set spans nodes (a refused
	// ROLLING_DEPENDENCY_CONFLICT) is replaced by stopping the whole closure
	// at once and starting the new generations in depends_on order. Entries
	// without it keep the refusal. Not baseline.
	AppReplaceAllV1 = Feature{GroupApp, SetAppReplaceAll, 1, ""}
	// AppTaskEngineRestartV1: the app-task-policy report that starts a Task
	// the engine stopped.
	AppTaskEngineRestartV1 = Feature{GroupApp, SetAppTaskEngineRestart, 1, ""}
	// AppIngressDomainPermitV1: an ingress step on shared gateway listeners
	// needs no Deploy permission on its gateway node (0.1.0 refused it with
	// NODE_ADMISSION_REQUIRED unless AllowedNodes held the node). Not baseline.
	AppIngressDomainPermitV1 = Feature{GroupApp, SetAppIngressDomainPermit, 1, ""}
	// AppCarriedReleaseV1: release-inputs of a binding still at the older
	// revision of a Task updated in place, closed against the newer claim
	// (0.1.0 refused it, so such an app could never retire: hsim-cluster
	// 2026-12-10). Added in 0.1.2.4 as an emergency fix; not baseline.
	AppCarriedReleaseV1 = Feature{GroupApp, SetAppCarriedRelease, 1, ""}
	// StorageBackupStoresV1: the backup-stores book and begin-volume-backup
	// with a Store.
	StorageBackupStoresV1 = Feature{GroupStorage, SetStorageBackupStores, 1, ""}
	// StorageVolumeRegisterPathsV1: register-fixed-volume takes a path
	// relative to <storage root>/tenants/<tenant>/, which the node creates
	// when it is missing. Raft keeps the path as written; an entry without
	// this feature keeps the absolute-path rule and its refusal texts. Not
	// baseline.
	StorageVolumeRegisterPathsV1 = Feature{GroupStorage, SetStorageVolumeRegisterPaths, 1, ""}
	// StorageDiskNamesV1: add-node-storage and the node-path backup stores
	// take "<disk>:/path", where <disk> is a managed disk or bundle name.
	// Raft keeps the path as written and each node resolves it to the
	// disk's current mount when it acts. An entry without this feature keeps
	// the absolute-path rule and its refusal. Not baseline.
	StorageDiskNamesV1 = Feature{GroupStorage, SetStorageDiskNames, 1, ""}
	// DNSRecordsV1: the dns-records book (dns-record-*, dns-slot-*,
	// dns-records-clear), and a domain-add stamps the domain's generation
	// (tree.Point.Since).
	DNSRecordsV1 = Feature{GroupDNS, SetDNSRecords, 1, ""}
	// MemberAbortJoinV1: abort-node-join of a learner whose entry is not
	// the directory's latest change (0.1.0 refused every such give-up as
	// invalid, so a stuck join could never be removed: vps1 2026-12-10).
	// Added in 0.1.2.1 by Jay's exception (2026-12-10 00:40 KST); not
	// baseline.
	MemberAbortJoinV1 = Feature{GroupMember, SetMemberAbortJoin, 1, ""}
	// MemberVPSFailDeleteV1: a vps-report failed with Delete moves a
	// failed create straight to deleting (0.1.0 kept it failed until an
	// admin deleted it). Added in 0.1.2.1 at Jay's request (2026-12-10
	// 00:37 KST); not baseline.
	MemberVPSFailDeleteV1 = Feature{GroupMember, SetMemberVPSFailDelete, 1, ""}
	// MemberNodeShellReadyOnChangeV1: the owner reports node shell readiness
	// only when Ready, Sudo or the policy revision changes (R14: Raft holds
	// changed facts, not periodic refreshes). Such a report is Latched: the
	// open verdict does not age it, and the owner checks freshness itself at
	// pick-up. Not baseline.
	MemberNodeShellReadyOnChangeV1 = Feature{GroupMember, SetMemberNodeShellReadyOnChange, 1, ""}
	// MemberNodeShellActivityMemoryV1: while a node shell session is open the
	// owner sends its byte counters and last activity to the leader's memory
	// only; Raft keeps the opened and closed facts (the closed report carries
	// the final counters). Not baseline.
	MemberNodeShellActivityMemoryV1 = Feature{GroupMember, SetMemberNodeShellActivityMemory, 1, ""}
	// MemberIngressLiveBackendsV1: the backends of a dynamic ingress come from
	// the live reports of the nodes running the tasks, ranked by the generation
	// order Raft keeps; Raft no longer carries the backend list or its binding
	// revision. Not baseline.
	MemberIngressLiveBackendsV1 = Feature{GroupMember, SetMemberIngressLiveBackends, 1, ""}
	// MemberNodeShellLiveV1: node shell session records live on the owner
	// node (node-local, bounded), and the cluster keeps only the policy and
	// grants. Not baseline.
	MemberNodeShellLiveV1 = Feature{GroupMember, SetMemberNodeShellLive, 1, ""}
	// MemberLiveHoldsV1: holds of bindings, volumes and addresses live in the
	// replicated live table (internal/live), granted through the leader with a
	// majority of voters storing each grant. Not baseline.
	MemberLiveHoldsV1 = Feature{GroupMember, SetMemberLiveHolds, 1, ""}
	// MemberIngressBackendGrantV1: a gateway placed for an app slot reaches
	// the slot's live backends through SFCP IngressConnect streams the
	// task's node accepts after checking the committed placement and the
	// generation order; the gateway is not an app network member. Not
	// baseline.
	MemberIngressBackendGrantV1 = Feature{GroupMember, SetMemberIngressBackendGrant, 1, ""}
	// MemberDNSShortNameV1: a managed DNS owner answers a name outside its
	// zones from the cluster first, as <name>.<asking app>.<zone> and then
	// <name>.<zone>, and forwards only what neither matches. Not baseline.
	MemberDNSShortNameV1 = Feature{GroupMember, SetMemberDNSShortName, 1, ""}
	// MemberNodeDirsV1: a member may ask another node for the sub-directory
	// names of one of its directories (SFCP NodeDirs); only nodes that
	// announce it are asked. Not baseline.
	MemberNodeDirsV1 = Feature{GroupMember, SetMemberNodeDirs, 1, ""}
	// MemberIngressDomainCertV1: a gateway node holds the key of the linked
	// certificate of a registered domain's apex although no route names it,
	// and its TLS handshake for that exact host uses it (then answers 404).
	// Not baseline.
	MemberIngressDomainCertV1 = Feature{GroupMember, SetMemberIngressDomainCert, 1, ""}
	// MemberSealExportV1: a voter answers the administrator's seal-export call
	// (userauth method seal-export): secret values and certificate keys come
	// back sealed to a recipient public key, nothing is written to the
	// cluster. Only nodes that announce it are asked. Not baseline.
	MemberSealExportV1 = Feature{GroupMember, SetMemberSealExport, 1, ""}
	// MemberExportableV1: the cluster's exportable setting (set-exportable).
	// The export calls answer only while it is on, and it is off until an
	// administrator turns it on, so only a cluster whose members all have
	// this takes the change. Not baseline.
	MemberExportableV1 = Feature{GroupMember, SetMemberExportable, 1, ""}
	// MemberWebDaemonV1: every server reads Host.WebDaemon and a StartTry's
	// Taken in a report, and takes web-handover-taken.
	MemberWebDaemonV1 = Feature{GroupMember, SetMemberWebDaemon, 1, ""}
	// MemberNodePauseV1: pause-node, resume-node and the pause-lift report.
	MemberNodePauseV1 = Feature{GroupMember, SetMemberNodePause, 1, ""}
	// MemberVPSCreateTimeoutV1: set-vps-create-timeout.
	MemberVPSCreateTimeoutV1 = Feature{GroupMember, SetMemberVPSCreateTimeout, 1, ""}
	// MemberIngressListV1: a server answers ingress-list, and as the owner of
	// rows answers ingress-observe-list. Clients use the read only while every
	// member has it, and read one mapping at a time otherwise. Not baseline.
	MemberIngressListV1 = Feature{GroupMember, SetMemberIngressList, 1, ""}
	// MemberHealthListV1: a server answers ingress-health-list and
	// node-drains, and ingress-health-observe for another. Clients use the
	// reads only while every member has it. Not baseline.
	MemberHealthListV1 = Feature{GroupMember, SetMemberHealthList, 1, ""}
	// MemberIngressSharedStreamsV1: a server takes the shared form of
	// IngressConnect. Asked of the two ends of a session only; a server that
	// lacks it is asked with one stream per connection. Not baseline.
	MemberIngressSharedStreamsV1 = Feature{GroupMember, SetMemberIngressSharedStreams, 1, ""}
	// MemberIngressMultiPathV1: a server takes a second attachment of a
	// shared ingress path beside the first.
	MemberIngressMultiPathV1 = Feature{GroupMember, SetMemberIngressMultiPath, 1, ""}
	// MemberProviderKeyCarrierV1: provider-key with a carrier, a loan to the
	// person whose session asks. Announce only.
	MemberProviderKeyCarrierV1 = Feature{GroupMember, SetMemberProviderKeyCarrier, 1, ""}
	// MemberVPNKeysV1: an account's VPN access keys. It is in neither Own nor
	// Late yet: a users book with such a key cannot be read by an older
	// build, and nothing can use the key before the VPN seats exist.
	MemberVPNKeysV1 = Feature{GroupMember, SetMemberVPNKeys, 1, ""}
	// MemberVirtualAppsV1: virtual apps and the addresses reserved for VPN
	// keys. In neither Own nor Late yet, like MemberVPNKeysV1.
	MemberVirtualAppsV1 = Feature{GroupMember, SetMemberVirtualApps, 1, ""}
	// MemberBackendReportSyncV1: an owner reports its live ingress backends
	// to a gateway through SFCP BackendSync, which answers every item
	// (accepted, stale, superseded, parked, refused with a reason) and the hash
	// of what the gateway holds of that owner, and takes the owner's whole set
	// as one snapshot. Asked of the two ends of a session only; with a gateway
	// that lacks it the plain report is sent. Not baseline.
	MemberBackendReportSyncV1 = Feature{GroupMember, SetMemberBackendReportSync, 1, ""}
	// MemberNodeEngineV1: a member may ask another node about its container
	// engine (SFCP NodeEngine); only nodes that announce it are asked. Not
	// baseline.
	MemberNodeEngineV1 = Feature{GroupMember, SetMemberNodeEngine, 1, ""}
	// MemberNodeEngineChangeV1: a node takes an administrator's change of its
	// engine settings and restarts its engine. Not baseline.
	MemberNodeEngineChangeV1 = Feature{GroupMember, SetMemberNodeEngineChange, 1, ""}
	// MemberImageProgressV1: node reports carry how far image pulls are.
	// Sent only while every member has it: an older one refuses the report.
	// Not baseline.
	MemberImageProgressV1 = Feature{GroupMember, SetMemberImageProgress, 1, ""}
)

var featureTable = []struct {
	f    Feature
	desc string
}{
	{MemberBackendReportSyncV1, "an owner node's live ingress backends reach a gateway through an answered channel, so a report the gateway did not keep is noticed and sent again without restarting either node"},
	{MemberImageProgressV1, "`app show` says how much of an image a server has downloaded and whether the pull still moves"},
	{MemberNodeEngineChangeV1, "an administrator can change a node's engine settings and restart its engine from the screen and the CLI"},
	{MemberNodeEngineV1, "an administrator can see what a node's container engine runs, how it is set and whether it needs a restart, and which containers are short of memory, processor or disk"},
	{NetworkTransitV1, "transit sessions through another member (SFCP purpose 25)"},
	{NetworkRotatedClosureV1, "a server leaves a network it joined with an earlier key (after node rotate-key)"},
	{NetworkDrainedTunnelsV1, "system network route changes keep a draining member drained"},
	{NetworkLeaveDNSV1, "a managed DNS view leaves a leaving network member out instead of being refused"},
	{NetworkLeaveDNSAppliedV1, "a DNS owner that applied a view without a leaving member ends its coverage of it"},
	{IngressTreeV1, "the ingress tree: minimal errors, @seafield error target, host blocks, reserved /.seafield"},
	{AppIngressSharedRuntimeV1, "an app ingress whose shared gateway listeners changed is updated in place, not replaced"},
	{AppObservationFactsV1, "an app run begun after the activation keeps only facts of its owner observations in the cluster record"},
	{CertificateStoreV1, "the certificate store, deleting a linked certificate included"},
	{AccountCredentialRevisionsV1, "per-credential revisions: changing one credential ends only its own sessions"},
	{AccountSessionRenewV1, "session Lifetime and session-renew: a password or token session renewed while alive"},
	{AccountCompatCredentialsV1, "compat passwords and tokens for tools that cannot log in to the cluster (docker login), access policy"},
	{StateLedgerRotationV1, "ledger rotation once a state has used a feature (control/features-used)"},
	{StateLedgerReleaseV1, "a user operation releases its own settled request receipts from the 256-entry ledger (tombstones keep duplicate refusal)"},
	{StateRefusalCodesV1, "a refused (NotMet) receipt carries the closed code of the refusal next to its unchanged reason"},
	{StateTombstonePurgeV1, "the leader purges the deleted checkpoint parts (tombstones) that control books leave in the state"},
	{AccountRecoveryCardsV1, "recovery cards: replace lost login methods with a 100-cell card, root-majority reissue"},
	{ImageTrustPrefixV1, "tenant trust path prefixes: REGISTRY/PREFIX/** trusts every repository under PREFIX"},
	{AccountSelfPasswordV1, "an account sets or changes its own password, and an administrator can replace a forgotten one"},
	{AccountDeleteV1, "account delete: a turned-off account is deleted and its ID never reused"},
	{AccountCompatFederationV1, "external JWT exchange: a CI or IdP token checked against registered keys for an access token"},
	{AppWorkloadMemoryBudgetV1, "workloads get a soft memory limit and a swap allowance, and a node keeps a system reserve out of what they may reserve"},
	{AppIngressGatewayGrantV1, "an app node used only as an ingress gateway takes no network step in the plan"},
	{AppDeleteV1, "delete an app that is down: its record, history and CD policy go, shared resources stay"},
	{AppReplaceAllV1, "an app deploy asked to replace everything at once stops a change that cannot be rolled node by node as a whole and starts the new generations in depends_on order"},
	{AppSurgeLateReportV1, "a rolling replacement finishes although the new container reported after the old one was gone and before its removal finished"},
	{AppDeploymentTakeoverV1, "a deploy with different content replaces a rollout whose new containers are not healthy yet, while the old ones keep serving"},
	{AppFailedBaseV1, "a deploy after a failed one replaces the containers the failed one never changed, instead of waiting or being refused"},
	{AppRegistryServerIDV1, "a registry can be created on a server whose id starts with a digit"},
	{AppDownRemovedV1, "an app can be taken down while a deploy that removes a service is stalled"},
	{AppAbandonedFenceV1, "an app with an address on a forcibly removed server can be taken down"},
	{AppIngressReplicaSetV1, "a server added to nodes: or another replica count changes a running ingress in place"},
	{AppVerifyingTakeoverV1, "a corrected file can be deployed over a deploy that waits for ever on a health or route check"},
	{AppTakeoverAddressesV1, "a deploy that replaces a stalled one works for containers that have addresses, instead of failing"},
	{AppTaskStartV1, "an app container that the engine stopped is recorded when it starts again, so it starts again after every stop, and a start that fails is tried again"},
	{AppKeptTaskStartV1, "an app container that a later deploy left as it was also starts again after the engine stopped it, and can be restarted more than once"},
	{AppStartTriesV1, "an app container that keeps stopping after a server restart is handed to the automatic response, and app show says how often it was started"},
	{AppWaitForV1, "a service may name what a start after a reboot or an abnormal end waits for"},
	{AppExitCheckV1, "a lifecycle check of phase exit may be written for a service"},
	{AppTenantNameReuseV1, "a deleted tenant's name can be used for a new tenant"},
	{AppDeletedNameReuseV1, "a deleted registry's or volume's name can be used again"},
	{AppPauseWaitV1, "a deploy that needs a paused server is accepted and goes on after the pause"},
	{AppSurgeDependentsV1, "changing one service no longer stops it first because an unchanged service on its server depends on it"},
	{AppSurgeNewListenerV1, "adding a line on another gateway together with new images no longer leaves the deploy unfinished"},
	{AppHeldListenerDrainV1, "changing a line's health path together with new images no longer leaves the deploy unfinished"},
	{AppSurgeReplanV1, "a moved image tag or a changed connection need replaces a service side by side instead of stopping it first"},
	{AppTakeoverInputsV1, "a deploy that takes over a stuck one leaves the secrets of the containers that keep running"},
	{AppSecretScopePinsV1, "an app may use a secret made for it alone (sfcli secret create --app)"},
	{AppTakeoverSourcesV1, "a deploy that replaces a stalled one also works after several stalled deploys in a row"},
	{AppFolderBuildV1, "sfcli build builds a local folder, and a ZIP is uploaded as a stream that continues where it stopped"},
	{AppReplicaServerIDV1, "a service placed on several servers runs on ones whose id starts with a digit, in a network with managed DNS"},
	{AppWaveSplitV1, "a replaced service that may run twice for a while keeps doing so when another service of its server mounts a volume"},
	{AppWaveSplitAddedV1, "it keeps doing so when the deploy also adds a service to that server"},
	{AppSurgeNeedsV1, "a surge replacement also starts the services and networks the deploy adds that the new containers depend on, instead of waiting for them forever"},
	{AppSurgeIngressV1, "a deploy that changes a listener along with the containers behind it finishes instead of waiting for the listener to drain"},
	{AppPruneRemovedV1, "a deploy can remove the services that left the file, after the new ones serve"},
	{AppReplicaGoneV1, "a deploy removes the containers a service no longer has a server or place for"},
	{AppOneShotEdgeV1, "replacing a service that runs once and exits leaves the services that waited for it running, also across nodes"},
	{AppOneShotWaveV1, "a deploy that replaces a service which runs once and exits goes on when that service completed, instead of waiting for it to be healthy"},
	{AppVolumeWaitV1, "app show says when a disk under a running app was taken out, or is back and the app needs a restart"},
	{AppImageFirstV1, "a deploy that must stop old containers before it starts new ones keeps the old ones running until their servers have the new images"},
	{AppRetiredBackendReportV1, "an app taken down while its deploy runs old and new containers behind an ingress finishes"},
	{AppLostListenerV1, "an app whose gateway node was removed by force can be deployed and taken down again"},
	{AppMaintenanceV1, "sfcli ingress maintenance on puts another app or a page in front of all of an app's addresses"},
	{AppStandaloneAgainV1, "a standalone container that a later deploy left as it was is restarted as its policy says, and a canceled restart is tried again"},
	{AppRouteRequestsV1, "the requests limit of an app.yaml ingress line applies, and requests over it wait in the queue"},
	{AppIngressErrorRulesV1, "an app.yaml ingress line may say what answers its failed requests (errors)"},
	{AppCDCarriedPlanV1, "a CD app whose ingress is on a server of another tenant takes new commits and finishes a sync that stops containers first"},
	{AppIngressDefaultsKeptV1, "a server with no limit of its own keeps room for 4096 ingress requests and 256 MiB of buffers while apps run on it"},
	{AppTenantFinishBooksV1, "a tenant with egress rules, registry sources or ingress domains can be deleted to the end"},
	{AppSurgeDownV1, "an app can be taken down while its deploy still runs old and new containers side by side"},
	{AppTagHoldPlanV1, "a deploy that changes some containers of an app whose other images are named by an unmoved tag replaces the changed ones side by side instead of failing"},
	{AppHeldReplanV1, "a deploy waiting for its image tags no longer waits forever when the state changed meanwhile: it is planned again, or ends as failed with the old containers left running"},
	{AppIngressRouteSetV1, "an app ingress whose routes were added, removed or reordered (the backend services unchanged) is updated in place, not replaced"},
	{AppIngressServiceSetV1, "an app ingress that reaches another set of services (a service joined or left, the others unchanged) is updated in place, not replaced"},
	{AppIngressLineCloseV1, "a deploy closes an app ingress whose lines left the file, without prune, so its paths stop answering"},
	{AppIngressDefaultsV1, "a new ingress of an app starts at 256 concurrent requests and 1024 connections (the tenant's ingress limit still lowers them), not 64 and 256"},
	{AppBindingNeedsV1, "a deploy replaces a Task whose live binding's needs differ from the new plan's (a trust or registry-source change), so the container reads the new needs"},
	{AppInputsCarryV1, "an inputs stage updated in place (a trust or secret change) no longer refuses every report of the stage, and a full report ledger drops its refused receipts"},
	{AppFollowedAbsentV1, "a whole replacement that stopped a followed singleton Task no longer denies the permits of the listeners and DNS that wait to release its address"},
	{AppGatewayConsumerV1, "a gateway node's granted backend needs no network consumer slot in the cluster's admission, so the app's permits are no longer denied"},
	{AppGatewayBackendGrantV1, "an ingress-only gateway node serves its app's backends through the owner's grant instead of a network membership it does not have"},
	{AppGatewayApprovalV1, "the Group approval planning of a deploy to an ingress-only gateway node judges the plan with the verdicts it was made with"},
	{AppGatewayStepNodeV1, "a step of an ingress-only gateway node is judged by the plan's step node on every progress path, not only at begin-app"},
	{AppNetworkRefOwnShareV1, "a network member joining or leaving does not replace the Tasks of an app that uses the network"},
	{AppNodeMemoryOverridesV1, "a node's reserve and workload swap budget from node.yaml are committed with its hardware, so the planner budgets by the same values"},
	{AppTaskImageDigestV1, "task image digests; a deploy re-creates the services whose image tag moved"},
	{AppTaskEngineRestartV1, "an app task the engine stopped (engine stop, server reboot) starts again"},
	{AppIngressDomainPermitV1, "an app ingress on the shared gateway listeners needs the domain permit, not a Deploy grant on the gateway node"},
	{AppCarriedReleaseV1, "an app whose task was updated in place before it went down can still retire"},
	{StorageVolumeRegisterPathsV1, "a Volume can be registered with a path relative to the tenant's directory under a storage root; the node creates it"},
	{StorageDiskNamesV1, "a storage root or node-path backup store can be written as <disk>:/path, a managed disk or bundle by name"},
	{StorageBackupStoresV1, "backup stores: named node-path places for Volume backups, chosen per backup, with retention"},
	{DNSRecordsV1, "domain records: the records a domain should have, each value written or taken from a node's external addresses"},
	{MemberAbortJoinV1, "a stuck join is given up even after other servers' membership changes"},
	{MemberVPSFailDeleteV1, "a VPS whose create failed is deleted by the leader without an admin"},
	{MemberNodeShellLiveV1, "node shell session records are kept on the owner node, not in the cluster state"},
	{MemberIngressLiveBackendsV1, "ingress backends are reported live by the nodes running the tasks; the cluster keeps only their generation order"},
	{MemberNodeDirsV1, "an administrator can browse a node's directories (names only, one level at a time) when choosing a storage root or backup store path"},
	{MemberDNSShortNameV1, "a managed DNS answers a relative name from the cluster (the asking app's names, then the zone's) before forwarding it to an upstream"},
	{MemberIngressDomainCertV1, "a registered domain with no route answers its own host with its certificate (then a 404) on the gateway nodes"},
	{MemberIngressBackendGrantV1, "a gateway reaches the backends of the app slots it is placed for through a stream the task's node opens, without joining the app network"},
	{MemberLiveHoldsV1, "bindings, volumes and addresses are held through a live table on every voter, not in the cluster state"},
	{MemberNodeShellActivityMemoryV1, "open node shell activity is kept in the leader's memory, not written to the cluster"},
	{MemberNodeShellReadyOnChangeV1, "node shell readiness is written to the cluster only when it changes, not every 10 seconds"},
	{MemberWebDaemonV1, "cluster status says whether the web daemon of a server is there, and the web marks a hand-over it took"},
	{MemberNodePauseV1, "a server can be cleared before a reboot (node pause) and its containers start again after it"},
	{MemberVPSCreateTimeoutV1, "a system administrator can set how long a VPS create may take (10 minutes unless set)"},
	{MemberExportableV1, "the export calls answer only while an administrator has turned the cluster's exportable setting on (off by default)"},
	{MemberHealthListV1, "the down backends and drains of every server are read in one call each, instead of one call a server"},
	{MemberIngressSharedStreamsV1, "backend connections between two servers are carried over a few shared streams"},
	{MemberIngressMultiPathV1, "backend connections between two servers use a relay beside the direct path when both turn it on"},
	{MemberProviderKeyCarrierV1, "a provider key is lent to the person who pressed the button in the web, with that person's right"},
	{MemberVPNKeysV1, "an account registers and revokes VPN access keys"},
	{MemberVirtualAppsV1, "a tenant declares virtual apps and VPN keys get fixed addresses in them"},
	{MemberIngressListV1, "ingresses are listed up to 32 at a time, asking each owner server once, instead of one at a time"},
	{MemberSealExportV1, "an administrator can take secret values and certificate keys out of the cluster sealed to a new cluster's import key, for the move to the next minor version"},
}

// Baseline reports whether f is part of the 0.1.0 baseline: a mainline v1
// of a set in the table other than network-transit. A Raft entry never names
// one, and nothing is refused for one.
func Baseline(f Feature) bool {
	f = f.Normalize()
	if f.Postfix != "" || f.Version != 1 || f.Group == GroupNetwork && f.Set == SetNetworkTransit || f.Group == GroupMember || f.Group == GroupState && (f.Set == SetStateTombstonePurge || f.Set == SetStateLedgerRelease || f.Set == SetStateRefusalCodes) || f.Group == GroupApp && (f.Set == SetAppCarriedRelease || f.Set == SetAppIngressSharedRuntime || f.Set == SetAppIngressDomainPermit || f.Set == SetAppObservationFacts || f.Set == SetAppWorkloadMemoryBudget || f.Set == SetAppNodeMemoryOverrides || f.Set == SetAppIngressGatewayGrant || f.Set == SetAppNetworkRefOwnShare || f.Set == SetAppGatewayStepNode || f.Set == SetAppGatewayApproval || f.Set == SetAppGatewayBackendGrant || f.Set == SetAppGatewayConsumer || f.Set == SetAppFollowedAbsent || f.Set == SetAppInputsCarry || f.Set == SetAppBindingNeeds || f.Set == SetAppIngressDefaults || f.Set == SetAppIngressRouteSet || f.Set == SetAppIngressServiceSet || f.Set == SetAppIngressLineClose || f.Set == SetAppSurgeLateReport || f.Set == SetAppTagHoldPlan || f.Set == SetAppSurgeDown || f.Set == SetAppDeploymentTakeover || f.Set == SetAppFailedBase || f.Set == SetAppSurgeNeeds || f.Set == SetAppWaveSplit || f.Set == SetAppWaveSplitAdded || f.Set == SetAppRetiredBackendReport || f.Set == SetAppRegistryServerID || f.Set == SetAppReplicaServerID || f.Set == SetAppOneShotWave || f.Set == SetAppOneShotEdge || f.Set == SetAppDownRemoved || f.Set == SetAppTaskStart || f.Set == SetAppKeptTaskStart || f.Set == SetAppSurgeIngress || f.Set == SetAppReplaceAll || f.Set == SetAppTakeoverAddresses || f.Set == SetAppAbandonedFence || f.Set == SetAppDelete || f.Set == SetAppImageFirst || f.Set == SetAppMaintenance || f.Set == SetAppLostListener || f.Set == SetAppStandaloneAgain || f.Set == SetAppStartTries || f.Set == SetAppExitCheck || f.Set == SetAppSurgeDependents || f.Set == SetAppRouteRequests || f.Set == SetAppFolderBuild || f.Set == SetAppCDCarriedPlan || f.Set == SetAppIngressDefaultsKept || f.Set == SetAppWaitFor || f.Set == SetAppTenantFinishBooks || f.Set == SetAppSurgeNewListener || f.Set == SetAppHeldReplan || f.Set == SetAppTenantNameReuse || f.Set == SetAppHeldListenerDrain || f.Set == SetAppDeletedNameReuse || f.Set == SetAppPauseWait || f.Set == SetAppVolumeWait || f.Set == SetAppIngressErrorRules || f.Set == SetAppPruneRemoved || f.Set == SetAppSurgeReplan || f.Set == SetAppTakeoverInputs || f.Set == SetAppSecretScopePins || f.Set == SetAppIngressReplicaSet || f.Set == SetAppReplicaGone || f.Set == SetAppVerifyingTakeover || f.Set == SetAppTakeoverSources) {
		return false
	}
	return slices.ContainsFunc(featureTable, func(e struct {
		f    Feature
		desc string
	}) bool {
		return e.f == f
	})
}

// Own is the feature set this build announces: the 0.1.0 baseline v1s
// (Baseline) and anything beyond them.
// One name per line in name order (TestOwnListSorted), so PRs that add
// features insert at different lines and rarely conflict.
var Own = mustFeatures(
	AccountCompatCredentialsV1,
	AccountCompatFederationV1,
	AccountCredentialRevisionsV1,
	AccountDeleteV1,
	AccountRecoveryCardsV1,
	AccountSelfPasswordV1,
	AccountSessionRenewV1,
	AppAbandonedFenceV1,
	AppBindingNeedsV1,
	AppCDCarriedPlanV1,
	AppCarriedReleaseV1,
	AppDeleteV1,
	AppDeletedNameReuseV1,
	AppDeploymentTakeoverV1,
	AppDownRemovedV1,
	AppExitCheckV1,
	AppFailedBaseV1,
	AppFolderBuildV1,
	AppFollowedAbsentV1,
	AppGatewayApprovalV1,
	AppGatewayBackendGrantV1,
	AppGatewayConsumerV1,
	AppGatewayStepNodeV1,
	AppHeldListenerDrainV1,
	AppHeldReplanV1,
	AppImageFirstV1,
	AppIngressDefaultsKeptV1,
	AppIngressDefaultsV1,
	AppIngressDomainPermitV1,
	AppIngressErrorRulesV1,
	AppIngressGatewayGrantV1,
	AppIngressLineCloseV1,
	AppIngressReplicaSetV1,
	AppIngressRouteSetV1,
	AppIngressServiceSetV1,
	AppIngressSharedRuntimeV1,
	AppInputsCarryV1,
	AppKeptTaskStartV1,
	AppLostListenerV1,
	AppMaintenanceV1,
	AppNetworkRefOwnShareV1,
	AppNodeMemoryOverridesV1,
	AppObservationFactsV1,
	AppOneShotEdgeV1,
	AppOneShotWaveV1,
	AppPauseWaitV1,
	AppPruneRemovedV1,
	AppRegistryServerIDV1,
	AppReplaceAllV1,
	AppReplicaGoneV1,
	AppReplicaServerIDV1,
	AppRetiredBackendReportV1,
	AppRouteRequestsV1,
	AppSecretScopePinsV1,
	AppStandaloneAgainV1,
	AppStartTriesV1,
	AppSurgeDependentsV1,
	AppSurgeDownV1,
	AppSurgeIngressV1,
	AppSurgeLateReportV1,
	AppSurgeNeedsV1,
	AppSurgeNewListenerV1,
	AppSurgeReplanV1,
	AppTagHoldPlanV1,
	AppTakeoverAddressesV1,
	AppTakeoverInputsV1,
	AppTakeoverSourcesV1,
	AppTaskEngineRestartV1,
	AppTaskImageDigestV1,
	AppTaskStartV1,
	AppTenantFinishBooksV1,
	AppTenantNameReuseV1,
	AppVerifyingTakeoverV1,
	AppVolumeWaitV1,
	AppWaitForV1,
	AppWaveSplitAddedV1,
	AppWaveSplitV1,
	AppWorkloadMemoryBudgetV1,
	CertificateStoreV1,
	DNSRecordsV1,
	ImageTrustPrefixV1,
	IngressTreeV1,
	MemberAbortJoinV1,
	MemberBackendReportSyncV1,
	MemberDNSShortNameV1,
	MemberExportableV1,
	MemberHealthListV1,
	MemberImageProgressV1,
	MemberIngressBackendGrantV1,
	MemberIngressDomainCertV1,
	MemberIngressListV1,
	MemberIngressLiveBackendsV1,
	MemberIngressMultiPathV1,
	MemberIngressSharedStreamsV1,
	MemberLiveHoldsV1,
	MemberNodeDirsV1,
	MemberNodeEngineChangeV1,
	MemberNodeEngineV1,
	MemberNodePauseV1,
	MemberNodeShellActivityMemoryV1,
	MemberNodeShellLiveV1,
	MemberNodeShellReadyOnChangeV1,
	MemberProviderKeyCarrierV1,
	MemberSealExportV1,
	MemberVPSCreateTimeoutV1,
	MemberVPSFailDeleteV1,
	MemberWebDaemonV1,
	NetworkDrainedTunnelsV1,
	NetworkLeaveDNSAppliedV1,
	NetworkLeaveDNSV1,
	NetworkRotatedClosureV1,
	NetworkTransitV1,
	StateLedgerReleaseV1,
	StateLedgerRotationV1,
	StateRefusalCodesV1,
	StateTombstonePurgeV1,
	StorageBackupStoresV1,
	StorageDiskNamesV1,
	StorageVolumeRegisterPathsV1,
)

func mustFeatures(list ...Feature) Features {
	s, ok := NewFeatures(list...)
	if !ok {
		panic("buildinfo: invalid own feature set")
	}
	return s
}

// Late are the features of Own that the hello announces in a field of their
// own, which builds up to 0.1.2.61 skip. Every feature added to Own from now on
// is listed here too: builds up to 0.1.2.60 read a set of more than
// MaxFirstFeatures as no set at all, so the rest of Own stays within that.
var Late = mustFeatures(
	AppPruneRemovedV1,
	AppReplicaGoneV1,
	AppOneShotEdgeV1,
	AppDeploymentTakeoverV1,
	AppRegistryServerIDV1,
	AppIngressServiceSetV1,
	AppSurgeIngressV1,
	AppReplicaServerIDV1,
	AppDownRemovedV1,
	AppTakeoverAddressesV1,
	AppTakeoverInputsV1,
	AppSecretScopePinsV1,
	AppTakeoverSourcesV1,
	AppWaveSplitV1,
	AppImageFirstV1,
	AppWaveSplitAddedV1,
	AppRetiredBackendReportV1,
	AppLostListenerV1,
	AppMaintenanceV1,
	AppAbandonedFenceV1,
	AppIngressReplicaSetV1,
	AppTaskStartV1,
	AppKeptTaskStartV1,
	AppStartTriesV1,
	AppVerifyingTakeoverV1,
	AppStandaloneAgainV1,
	AppSurgeDependentsV1,
	AppSurgeNewListenerV1,
	AppHeldListenerDrainV1,
	AppSurgeReplanV1,
	MemberIngressSharedStreamsV1,
	MemberIngressMultiPathV1,
	MemberNodePauseV1,
	AppRouteRequestsV1,
	AppTenantFinishBooksV1,
	AppFolderBuildV1,
	NetworkTransitV1,
	AppCDCarriedPlanV1,
	AppIngressDefaultsKeptV1,
	MemberProviderKeyCarrierV1,
	AppWaitForV1,
	MemberBackendReportSyncV1,
	AppHeldReplanV1,
	AppExitCheckV1,
	AppTenantNameReuseV1,
	MemberNodeEngineV1,
	AppVolumeWaitV1,
	MemberVPSCreateTimeoutV1,
	StateRefusalCodesV1,
	MemberWebDaemonV1,
	AppDeletedNameReuseV1,
	AppPauseWaitV1,
	AppIngressErrorRulesV1,
	MemberNodeEngineChangeV1,
	MemberImageProgressV1,
)

// Limits on a set this build reads. 128 is the largest power of two that fits
// the hello frame with every postfix at MaxPostfix.
const (
	MaxFeatures      = 128
	MaxFirstFeatures = 64
	MaxPostfix       = 16
)

var postfixRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

// Mainline is the postfix a feature without one has.
const Mainline = "mainline"

// PostfixName is f's postfix, Mainline when it has none.
func (f Feature) PostfixName() string {
	if f.Postfix == "" {
		return Mainline
	}
	return f.Postfix
}

// Normalize lowercases the postfix (postfixes are case-insensitive and
// always written in lowercase, Jay 2026-11-28 08:45 KST) and stores an
// explicit Mainline postfix as the empty one.
func (f Feature) Normalize() Feature {
	f.Postfix = strings.ToLower(f.Postfix)
	if f.Postfix == Mainline {
		f.Postfix = ""
	}
	return f
}

// Valid reports whether f can be announced: a version from 1 and an empty
// or lowercase postfix.
func (f Feature) Valid() bool {
	return f.Version != 0 && (f.Postfix == "" || len(f.Postfix) <= MaxPostfix && postfixRE.MatchString(f.Postfix))
}

// Stable reports whether f is a mainline version, inside the compatibility
// promise.
func (f Feature) Stable() bool { return f.Normalize().Postfix == "" }

// SameSet reports whether f and o are versions of one feature set.
func (f Feature) SameSet(o Feature) bool { return f.Group == o.Group && f.Set == o.Set }

// Code is the 32-bit code: group in bits 31–24, set in 23–16, version in
// 15–0. Codes of one set sort by version.
func (f Feature) Code() uint32 {
	return uint32(f.Group)<<24 | uint32(f.Set)<<16 | uint32(f.Version)
}

// FeatureOf is the feature with the given code and postfix.
func FeatureOf(code uint32, postfix string) Feature {
	return Feature{uint8(code >> 24), uint8(code >> 16), uint16(code), postfix}
}

func compareFeatures(a, b Feature) int {
	if a.Code() != b.Code() {
		if a.Code() < b.Code() {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Postfix, b.Postfix)
}

// Range is a version range of one feature set, From to To inclusive, as
// codes. It holds stable versions only: a postfixed feature is matched
// exactly, never by a range.
type Range struct{ From, To uint32 }

// Versions is the range of versions from..to of the set (group, set).
func Versions(group, set uint8, from, to uint16) Range {
	return Range{Feature{group, set, from, ""}.Code(), Feature{group, set, to, ""}.Code()}
}

// From is the range of f's set from f's version up: the need of a frame or
// field that f introduced.
func From(f Feature) Range { return Versions(f.Group, f.Set, f.Version, 0xffff) }

// Contains reports whether f is a stable version inside r. A range that
// spans two sets contains nothing.
func (r Range) Contains(f Feature) bool {
	c := f.Code()
	return f.Stable() && r.From>>16 == r.To>>16 && c>>16 == r.From>>16 && r.From <= c && c <= r.To
}

// GroupName is the group's name in this build's table, or "g<N>".
func GroupName(g uint8) string {
	if n, ok := groupNames[g]; ok {
		return n
	}
	return "g" + strconv.Itoa(int(g))
}

// SetName is the feature set's written name ("network-transit"), with
// "g<N>"/"s<N>" for numbers this build does not know.
func SetName(group, set uint8) string {
	n, ok := setNames[[2]uint8{group, set}]
	if !ok {
		n = "s" + strconv.Itoa(int(set))
	}
	return GroupName(group) + "-" + n
}

// String is the written form, group-set-vN[-postfix].
func (f Feature) String() string {
	s := SetName(f.Group, f.Set) + "-v" + strconv.Itoa(int(f.Version))
	if f.Postfix != "" {
		s += "-" + f.Postfix
	}
	return s
}

// Known reports whether this build's table has f.
func (f Feature) Known() bool { return f.Description() != "" }

// Description is a one-line description of f from this build's table, or ""
// when this build does not know it.
func (f Feature) Description() string {
	for _, e := range featureTable {
		if e.f == f {
			return e.desc
		}
	}
	return ""
}

// Table lists this major's known features in order.
func Table() []Feature {
	out := make([]Feature, 0, len(featureTable))
	for _, e := range featureTable {
		out = append(out, e.f)
	}
	slices.SortFunc(out, compareFeatures)
	return out
}

// Features is a set of features. The zero value is the empty set. It is
// comparable: two sets are equal exactly when they hold the same features.
type Features struct {
	// enc is the canonical wire encoding (EncodeFeatures).
	enc string
}

// NewFeatures makes a set; ok is false when a feature is invalid or the set
// is larger than an announcement may be.
func NewFeatures(list ...Feature) (Features, bool) {
	list = slices.Clone(list)
	for i := range list {
		list[i] = list[i].Normalize()
	}
	slices.SortFunc(list, compareFeatures)
	list = slices.Compact(list)
	if len(list) > MaxFeatures {
		return Features{}, false
	}
	var b []byte
	for _, f := range list {
		if !f.Valid() {
			return Features{}, false
		}
		b = binary.LittleEndian.AppendUint32(b, f.Code())
		b = append(b, byte(len(f.Postfix)))
		b = append(b, f.Postfix...)
	}
	return Features{enc: string(b)}, true
}

// MustFeatures is NewFeatures for constant tables; it panics on a bad entry.
func MustFeatures(list ...Feature) Features {
	s, ok := NewFeatures(list...)
	if !ok {
		panic("buildinfo: invalid feature set")
	}
	return s
}

// List is the set's features in order.
func (s Features) List() []Feature {
	var out []Feature
	b := []byte(s.enc)
	for len(b) >= 5 {
		n := int(b[4])
		out = append(out, FeatureOf(binary.LittleEndian.Uint32(b), string(b[5:5+n])))
		b = b[5+n:]
	}
	return out
}

// Names are the written names in order (node reports carry them).
func (s Features) Names() []string {
	var out []string
	for _, f := range s.List() {
		out = append(out, f.String())
	}
	return out
}

// Empty reports whether s has no features.
func (s Features) Empty() bool { return s.enc == "" }

// Has reports whether f is in s.
func (s Features) Has(f Feature) bool { return slices.Contains(s.List(), f.Normalize()) }

// HasAll reports whether every feature of need is in s.
func (s Features) HasAll(need Features) bool {
	have := s.List()
	for _, f := range need.List() {
		if !slices.Contains(have, f) {
			return false
		}
	}
	return true
}

// And is the intersection of s and o.
func (s Features) And(o Features) Features {
	other := o.List()
	var both []Feature
	for _, f := range s.List() {
		if slices.Contains(other, f) {
			both = append(both, f)
		}
	}
	r, _ := NewFeatures(both...)
	return r
}

// Without is s less the features of o.
func (s Features) Without(o Features) Features {
	other := o.List()
	r, _ := NewFeatures(slices.DeleteFunc(s.List(), func(f Feature) bool { return slices.Contains(other, f) })...)
	return r
}

// Or is the union of s and o; ok is false when it would be too large.
func (s Features) Or(o Features) (Features, bool) {
	return NewFeatures(append(s.List(), o.List()...)...)
}

// Best is the highest stable version of the feature set (group, set) in s,
// or 0 when s has none of it. Postfixed versions never count.
func (s Features) Best(group, set uint8) uint16 {
	var best uint16
	for _, f := range s.List() {
		if f.Group == group && f.Set == set && f.Stable() && f.Version > best {
			best = f.Version
		}
	}
	return best
}

// Within reports whether s has a version inside r (stable only).
func (s Features) Within(r Range) bool {
	for _, f := range s.List() {
		if r.Contains(f) {
			return true
		}
	}
	return false
}

// Meets reports whether s has a version inside every range of needs.
func (s Features) Meets(needs ...Range) bool {
	for _, r := range needs {
		if !s.Within(r) {
			return false
		}
	}
	return true
}

// String is the written names joined by ','.
func (s Features) String() string { return strings.Join(s.Names(), ",") }

// Encode is the handshake form: for each feature in order, its 32-bit code
// little endian, the postfix length u8 and the postfix bytes.
// The empty set encodes as zero bytes.
func (s Features) Encode() []byte { return []byte(s.enc) }

// DecodeFeatures reads the handshake form. Only the canonical encoding is
// accepted (valid entries, in order, unique, within the limits).
func DecodeFeatures(b []byte) (Features, bool) {
	var list []Feature
	rest := b
	for len(rest) > 0 {
		if len(rest) < 5 || len(rest) < 5+int(rest[4]) || len(list) == MaxFeatures {
			return Features{}, false
		}
		n := int(rest[4])
		list = append(list, FeatureOf(binary.LittleEndian.Uint32(rest), string(rest[5:5+n])))
		rest = rest[5+n:]
	}
	s, ok := NewFeatures(list...)
	if !ok || s.enc != string(b) {
		return Features{}, false
	}
	return s, true
}

// ParseFeature reads a written name with this build's table; ok is false
// for a malformed name or a group/set name the table does not have.
func ParseFeature(name string) (Feature, bool) {
	m := writtenRE.FindStringSubmatch(name)
	if m == nil {
		return Feature{}, false
	}
	v, err := strconv.ParseUint(m[2], 10, 16)
	if err != nil {
		return Feature{}, false
	}
	for k := range setNames {
		if SetName(k[0], k[1]) == m[1] {
			f := Feature{k[0], k[1], uint16(v), m[3]}.Normalize()
			return f, f.Valid()
		}
	}
	if g, s, ok := numberedSet(m[1]); ok {
		f := Feature{g, s, uint16(v), m[3]}.Normalize()
		return f, f.Valid()
	}
	return Feature{}, false
}

var writtenRE = regexp.MustCompile(`^([a-z0-9]+-[a-z0-9-]+?)-v([1-9][0-9]{0,4})(?:-([A-Za-z][A-Za-z0-9]{0,15}))?$`)

// numberedSet reads "g<N>-s<M>" (or a known group with "s<M>").
func numberedSet(name string) (uint8, uint8, bool) {
	gs, ss, ok := strings.Cut(name, "-")
	if !ok || !strings.HasPrefix(ss, "s") {
		return 0, 0, false
	}
	var g uint64
	var err error
	found := false
	for n, gname := range groupNames {
		if gname == gs {
			g, found = uint64(n), true
		}
	}
	if !found {
		if !strings.HasPrefix(gs, "g") {
			return 0, 0, false
		}
		if g, err = strconv.ParseUint(gs[1:], 10, 8); err != nil || fmt.Sprint(g) != gs[1:] {
			return 0, 0, false
		}
	}
	s, err := strconv.ParseUint(ss[1:], 10, 8)
	if err != nil || fmt.Sprint(s) != ss[1:] {
		return 0, 0, false
	}
	return uint8(g), uint8(s), true
}
