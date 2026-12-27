// SPDX-License-Identifier: Apache-2.0

package control

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/tenancy"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// What stops a book's record of a tenant from reaching a later tenant of the
// same name.
const (
	tenantCleared   = "removed: by finish's TenantGone or by the create over the deleted row"
	tenantCounted   = "tenantInventory counts it, so none is live; a kept tombstone acts as after a delete inside a living tenant"
	tenantTombstone = "stays: bound to what is itself gone (a domain or volume generation)"
	tenantHistory   = "history: a signed origin or a past job, read only"
	tenantNone      = "not keyed by a tenant"
	tenantRealm     = "removed by the create over the deleted row; the vault keeps the realm's floor"
)

// tenantFields is every field or string-keyed map of a Raft book that can hold
// a tenant. A new one must be added here with its decision.
var tenantFields = map[string]string{
	"control.Vault VaultFloor.Realm":                                                                       tenantRealm,
	"control.Vault Vault.Floors{}":                                                                         tenantRealm,
	"access.Catalog Catalog.deleted{}":                                                                     tenantNone,
	"access.Catalog Catalog.members{}":                                                                     tenantCleared,
	"access.Catalog Catalog.revocations{}":                                                                 tenantNone,
	"access.Catalog Catalog.tenants":                                                                       tenantCleared,
	"access.Catalog Catalog.tenants{}":                                                                     tenantCleared,
	"access.Catalog Catalog.users{}":                                                                       tenantNone,
	"access.Catalog Credential.Tenants":                                                                    tenantCleared,
	"access.Catalog Membership.Tenant":                                                                     tenantCleared,
	"access.Catalog RetirementTarget.Tenant":                                                               tenantCleared,
	"access.Catalog TenantReport.Tenant":                                                                   tenantCleared,
	"access.Catalog VolumeFileFolderGrant.Tenant":                                                          tenantCleared,
	"access.Catalog VolumeFileGrant.Tenant":                                                                tenantCleared,
	"control.ClusterBackups Scope.Tenant":                                                                  tenantHistory,
	"control.IngressManagement Block.Tenant":                                                               tenantCleared,
	"control.IngressManagement IngressDrainChange.Tenant":                                                  tenantCleared,
	"control.IngressManagement IngressHistoryRecord.Tenant":                                                tenantHistory,
	"control.IngressManagement Scope.Tenant":                                                               tenantCleared,
	"control.IngressTreeState IngressTreeAuto.Tenant":                                                      tenantCleared,
	"control.IngressTreeState IngressTreeState.AutoStatus{}":                                               tenantCleared,
	"control.IngressTreeState IngressTreeState.Roots{}":                                                    tenantCleared,
	"control.IngressTreeState Owner.Tenant":                                                                tenantCleared,
	"control.IngressTreeState Scope.Tenant":                                                                tenantCleared,
	"control.IngressTreeState Static.Headers{}":                                                            tenantCleared,
	"control.IngressTreeState Target.Tenant":                                                               tenantCleared,
	"control.IngressTreeState Tree.Maintenance{}":                                                          tenantCleared,
	"control.IngressTreeState Tree.Points{}":                                                               tenantCleared,
	"control.IngressTreeState Tree.Slots{}":                                                                tenantCleared,
	"control.NodeCleanupBook Scope.Tenant":                                                                 tenantHistory,
	"control.NodeShellBook Scope.Tenant":                                                                   tenantHistory,
	"control.RootGrantBook RootGrant.Tenants":                                                              tenantCleared,
	"control.Vault ACL.TenantGrants":                                                                       tenantRealm,
	"control.Vault Approvals.records{}":                                                                    tenantRealm,
	"control.Vault Approvals.usages{}":                                                                     tenantRealm,
	"control.Vault Grant.Realm":                                                                            tenantRealm,
	"control.Vault Target.Realm":                                                                           tenantRealm,
	"control.Vault Target.Tenant":                                                                          tenantRealm,
	"control.Vault Tree.builtin{}":                                                                         tenantRealm,
	"control.Vault Tree.objects{}":                                                                         tenantRealm,
	"control.Vault Tree.profiles{}":                                                                        tenantRealm,
	"control.Vault Tree.tenant":                                                                            tenantRealm,
	"control.Vault Tree.writes{}":                                                                          tenantRealm,
	"control.Vault Use.Tenant":                                                                             tenantRealm,
	"control.Vault Vault.Trees{}":                                                                          tenantRealm,
	"control.Vault WriteObservation.Tenant":                                                                tenantRealm,
	"control.appCheckpoint AppDeliveryProgress.Tenant":                                                     tenantCounted,
	"control.appCheckpoint AppRevisionView.Tenant":                                                         tenantCounted,
	"control.appCheckpoint AppTaskPolicyReport.Tenant":                                                     tenantCounted,
	"control.appCheckpoint AppUploadBegin.Tenant":                                                          tenantCounted,
	"control.appCheckpoint AppUploadPart.Tenant":                                                           tenantCounted,
	"control.appCheckpoint Scope.Tenant":                                                                   tenantCounted,
	"control.appCheckpoint StandalonePolicyReport.Tenant":                                                  tenantCounted,
	"control.appCheckpoint Target.Tenant":                                                                  tenantCounted,
	"control.appCheckpoint TaskRestartPlan.Tenant":                                                         tenantCounted,
	"control.appCheckpoint Upload.Tenant":                                                                  tenantCounted,
	"control.appRow AppDeliveryProgress.Tenant":                                                            tenantCounted,
	"control.appRow AppRevisionView.Tenant":                                                                tenantCounted,
	"control.appRow AppTaskPolicyReport.Tenant":                                                            tenantCounted,
	"control.appRow AppUploadBegin.Tenant":                                                                 tenantCounted,
	"control.appRow AppUploadPart.Tenant":                                                                  tenantCounted,
	"control.appRow Scope.Tenant":                                                                          tenantCounted,
	"control.appRow StandalonePolicyReport.Tenant":                                                         tenantCounted,
	"control.appRow Target.Tenant":                                                                         tenantCounted,
	"control.appRow TaskRestartPlan.Tenant":                                                                tenantCounted,
	"control.backupStoresCheckpoint BackupStore.AllTenants":                                                tenantCleared,
	"control.backupStoresCheckpoint BackupStore.Tenants":                                                   tenantCleared,
	"control.backupStoresCheckpoint Scope.Tenant":                                                          tenantCleared,
	"control.clusterFirewallCheckpoint Scope.Tenant":                                                       tenantHistory,
	"control.diagnosticsReadCheckpoint Scope.Tenant":                                                       tenantHistory,
	"control.dnsRecordsCheckpoint Owner.Tenant":                                                            tenantTombstone,
	"control.dnsRecordsCheckpoint Scope.Tenant":                                                            tenantTombstone,
	"control.dnsRecordsCheckpoint dnsRecordsCheckpoint.Docs{}":                                             tenantTombstone,
	"control.dnsUpstreamsCheckpoint DNSUpstreamsLast.Tenant":                                               tenantCleared,
	"control.dnsUpstreamsCheckpoint DNSUpstreamsLast.TenantGone":                                           tenantCleared,
	"control.dnsUpstreamsCheckpoint Scope.Tenant":                                                          tenantCleared,
	"control.dnsUpstreamsCheckpoint dnsUpstreamsCheckpoint.Records{}":                                      tenantCleared,
	"control.egressCheckpoint Scope.Tenant":                                                                tenantCleared,
	"control.egressCheckpoint egressCheckpoint.Records{}":                                                  tenantCleared,
	"control.externalRegistryCheckpoint ExternalRegistryReaderClosed.Tenant":                               tenantCounted,
	"control.externalRegistryCheckpoint Grant.Realm":                                                       tenantCounted,
	"control.externalRegistryCheckpoint Scope.Tenant":                                                      tenantCounted,
	"control.externalRegistryCheckpoint Source.Tenant":                                                     tenantCounted,
	"control.externalRegistryCheckpoint SourceCertificateAuthority.Realm":                                  tenantCounted,
	"control.externalRegistryCheckpoint SourceCredential.Realm":                                            tenantCounted,
	"control.externalRegistryCheckpoint Use.Tenant":                                                        tenantCounted,
	"control.externalRegistryCheckpoint UseGone.Realm":                                                     tenantCounted,
	"control.externalRegistryCheckpoint UseGone.Tenant":                                                    tenantCounted,
	"control.imageMergeCheckpoint Scope.Tenant":                                                            tenantHistory,
	"control.ingressAppliedCheckpoint ingressAppliedCheckpoint.Nodes{}":                                    tenantNone,
	"control.registryCheckpoint Reservation.Tenant":                                                        tenantCounted,
	"control.registryCheckpoint Scope.Tenant":                                                              tenantCounted,
	"control.registryCheckpoint Specification.Tenant":                                                      tenantCounted,
	"control.tenantRegistrySourcesCheckpoint Scope.Tenant":                                                 tenantCleared,
	"control.tenantRegistrySourcesCheckpoint TenantRegistrySourcesLast.Tenant":                             tenantCleared,
	"control.tenantRegistrySourcesCheckpoint tenantRegistrySourcesCheckpoint.Records{}":                    tenantCleared,
	"control.volumeCheckpoint Scope.Tenant":                                                                tenantCounted,
	"control.volumeCheckpoint VolumeBackupLimit.Tenant":                                                    tenantCounted,
	"control.volumeCheckpoint volumeRow.RetainedDeletes{}":                                                 tenantCounted,
	"deployment.Bindings Bindings.floors{}":                                                                tenantCounted,
	"deployment.Bindings Bindings.live{}":                                                                  tenantCounted,
	"deployment.Bindings Grant.Realm":                                                                      tenantCounted,
	"deployment.Bindings Needs.FixedVolumes{}":                                                             tenantCounted,
	"deployment.Bindings Scope.Tenant":                                                                     tenantCounted,
	"deployment.Bindings Source.Realm":                                                                     tenantCounted,
	"deployment.Bindings SourceFact.Tenant":                                                                tenantCounted,
	"deployment.Bindings Use.Tenant":                                                                       tenantCounted,
	"lifecycle.Catalog ScriptRecord.Tenant":                                                                tenantCounted,
	"lifecycle.Catalog SourceFact.Tenant":                                                                  tenantCounted,
	"lifecycle.Catalog TenantPolicy.Tenant":                                                                tenantCleared,
	"lifecycle.Catalog Use.Tenant":                                                                         tenantCounted,
	"lifecycle.Catalog catalogRecord.Policies{}":                                                           tenantCleared,
	"lifecycle.Catalog catalogRecord.Publications{}":                                                       tenantCounted,
	"lifecycle.Catalog catalogRecord.Scripts{}":                                                            tenantCounted,
	"lifecycle.Catalog catalogRecord.Uses{}":                                                               tenantCounted,
	"nodestorage.Catalog Catalog.floors{}":                                                                 tenantCleared,
	"nodestorage.Catalog Catalog.roots{}":                                                                  tenantCleared,
	"nodestorage.Catalog Definition.AllTenants":                                                            tenantCleared,
	"nodestorage.Catalog Definition.Tenants":                                                               tenantCleared,
	"services.Authority Approval.Tenant":                                                                   tenantCounted,
	"services.Authority Authority.archives{}":                                                              tenantCounted,
	"services.Authority Binding.Tenant":                                                                    tenantCounted,
	"services.Authority Book.allocations{}":                                                                tenantCounted,
	"services.Authority Book.floors{}":                                                                     tenantCounted,
	"services.Authority Book.left{}":                                                                       tenantCounted,
	"services.Authority Book.pools{}":                                                                      tenantCounted,
	"services.Authority Book.previous{}":                                                                   tenantCounted,
	"services.Authority Network.Tenant":                                                                    tenantCounted,
	"services.Authority NetworkClosure.Tenant":                                                             tenantCounted,
	"services.Authority RouteClosure.SourceTenant":                                                         tenantCounted,
	"services.Authority RouteClosure.Tenant":                                                               tenantCounted,
	"services.Authority Source.Tenant":                                                                     tenantCounted,
	"services.Authority referenceState.Floors{}":                                                           tenantCounted,
	"services.Authority referenceState.Scopes{}":                                                           tenantCounted,
	"tenancy.Networks Approval.Tenant":                                                                     tenantCounted,
	"tenancy.Networks Binding.Tenant":                                                                      tenantCounted,
	"tenancy.Networks BridgeEnd.Tenant":                                                                    tenantCounted,
	"tenancy.Networks Network.Tenant":                                                                      tenantCounted,
	"tenancy.Networks NetworkClosure.Tenant":                                                               tenantCounted,
	"tenancy.Networks Networks.bridges{}":                                                                  tenantCounted,
	"tenancy.Networks Networks.changes{}":                                                                  tenantCounted,
	"tenancy.Networks Networks.networks{}":                                                                 tenantCounted,
	"tenancy.Networks Networks.routes{}":                                                                   tenantCounted,
	"tenancy.Networks Networks.servers{}":                                                                  tenantCounted,
	"tenancy.Networks RouteClosure.SourceTenant":                                                           tenantCounted,
	"tenancy.Networks RouteClosure.Tenant":                                                                 tenantCounted,
	"tenancy.Quotas NodeLimit.Tenant":                                                                      tenantCleared,
	"tenancy.Quotas Quotas.limits{}":                                                                       tenantCleared,
	"tenancy.Quotas Quotas.reservations{}":                                                                 tenantCounted,
	"tenancy.Quotas Quotas.servers{}":                                                                      tenantNone,
	"tenancy.Quotas Reservation.Tenant":                                                                    tenantCounted,
	"tree.Tree Owner.Tenant":                                                                               tenantCleared,
	"tree.Tree Static.Headers{}":                                                                           tenantCleared,
	"tree.Tree Target.Tenant":                                                                              tenantCleared,
	"tree.Tree Tree.Maintenance{}":                                                                         tenantCleared,
	"tree.Tree Tree.Points{}":                                                                              tenantCleared,
	"tree.Tree Tree.Slots{}":                                                                               tenantCleared,
	"control.ImageBuildCatalog ContextSpec.Arguments{}":                                                    tenantCounted,
	"control.ImageBuildCatalog ContextSpec.Tenant":                                                         tenantCounted,
	"control.ImageBuildCatalog ExternalRegistryReadSelection.Tenant":                                       tenantCounted,
	"control.ImageBuildCatalog GitSavePlan.Tenant":                                                         tenantCounted,
	"control.ImageBuildCatalog Grant.Realm":                                                                tenantCounted,
	"control.ImageBuildCatalog ImageBuildAutomaticGitReport.Tenant":                                        tenantCounted,
	"control.ImageBuildCatalog ImageBuildCacheAutomaticReport.Tenant":                                      tenantCounted,
	"control.ImageBuildCatalog ImageBuildCachePruneReport.Tenant":                                          tenantCounted,
	"control.ImageBuildCatalog ImageBuildGitObservationReport.Tenant":                                      tenantCounted,
	"control.ImageBuildCatalog ImageBuildJobReport.Tenant":                                                 tenantCounted,
	"control.ImageBuildCatalog ImageBuildOwnerReport.Tenant":                                               tenantCounted,
	"control.ImageBuildCatalog ImageBuildVersionRecord.Tenant":                                             tenantCounted,
	"control.ImageBuildCatalog JobSpec.Tenant":                                                             tenantCounted,
	"control.ImageBuildCatalog Policy.Tenant":                                                              tenantCounted,
	"control.ImageBuildCatalog Scope.Tenant":                                                               tenantCounted,
	"control.ImageBuildCatalog SecretMount.Realm":                                                          tenantCounted,
	"control.ImageBuildCatalog UploadScope.Tenant":                                                         tenantCounted,
	"control.ImageBuildCatalog Use.Tenant":                                                                 tenantCounted,
	"control.ImageBuildCatalog UseGone.Realm":                                                              tenantCounted,
	"control.ImageBuildCatalog UseGone.Tenant":                                                             tenantCounted,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.CompactRecord] Scope.Tenant":    tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.ImageCacheRecord] Scope.Tenant": tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] ExternalRegistryReadSelection.Tenant": tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] RegistryMaintenanceChange.Tenant":     tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] RegistryPruneFact.Tenant":             tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] Reservation.Tenant":                   tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] Scope.Tenant":                         tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] Source.Tenant":                        tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] SourceCertificateAuthority.Realm":     tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] SourceCredential.Realm":               tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.RegistryMaintenanceRecord] Specification.Tenant":                 tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] Cause.Tenant":                                      tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] DNSUpstream.Tenant":                                tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] Host.RootTenants":                                  tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] ImageFetch.Tenant":                                 tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] RegistryPull.Tenant":                               tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] Scope.Tenant":                                      tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] StartTry.Tenant":                                   tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] Task.Tenant":                                       tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] TunnelWait.Tenant":                                 tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] Usage.Tenant":                                      tenantHistory,
	"control.NodeJobs[github.com/jay94ks/seafield/internal/cluster/control.TunnelRecord] VolumeWait.Tenant":                                 tenantHistory,
	"control.virtualAppsCheckpoint Scope.Tenant":       tenantHistory,
	"control.virtualAppsCheckpoint VirtualApp.Tenant":  tenantCleared,
	"control.vpnAddressesCheckpoint Scope.Tenant":      tenantHistory,
	"control.vpnAddressesCheckpoint VPNAddress.Tenant": tenantCleared,
	"control.vpnAddressesCheckpoint VPNPool.Tenant":    tenantCleared,
	"control.VolumeShares Scope.Tenant":                tenantTombstone,
}

// tenantBookTypes are the decoded types of each Raft book, with the types of
// the parts a book keeps as bytes.
var tenantBookTypes = map[string][]any{
	NodeShellKey: {NodeShellBook{}}, NodeHardwareKey: {NodeHardwareBook{}}, DNSUpstreamsKey: {dnsUpstreamsCheckpoint{}},
	DNSRecordsKey: {dnsRecordsCheckpoint{}}, ClusterFirewallKey: {clusterFirewallCheckpoint{}}, BackupStoresKey: {backupStoresCheckpoint{}},
	DiagnosticsReadKey: {diagnosticsReadCheckpoint{}}, RootGrantsKey: {RootGrantBook{}}, EgressKey: {egressCheckpoint{}},
	ProviderAccountsKey: {ProviderAccountsCatalog{}}, VPSKey: {VPSCatalog{}}, OwnedVPSKey: {OwnedVPSCatalog{}},
	VolumeSharesKey: {VolumeShares{}}, ImageCacheKey: {ImageCacheJobs{}}, TunnelReconnectKey: {TunnelReconnections{}},
	CompactKey: {Compactions{}}, ClusterBackupKey: {ClusterBackups{}}, CertificatesKey: {certstore.Catalog{}},
	CredentialsKey: {}, IngressManagementKey: {IngressManagement{}}, IngressTreeKey: {tree.Tree{}, IngressTreeState{}},
	IngressAppliedKey: {ingressAppliedCheckpoint{}}, AppFactsKey: {appFactsRecord{}}, TombstonePurgeKey: {TombstonePurgeRecord{}},
	ImageBuildKey: {ImageBuildCatalog{}}, RegistryMaintenanceKey: {RegistryMaintenanceJobs{}}, ExternalRegistriesKey: {externalRegistryCheckpoint{}},
	TenantRegistrySourcesKey: {tenantRegistrySourcesCheckpoint{}}, ImageMergeKey: {imageMergeCheckpoint{}}, RegistriesKey: {registryCheckpoint{}},
	LifecycleKey: {checker.Catalog{}}, NodeStorageKey: {nodestorage.Catalog{}}, VaultKey: {Vault{}},
	AppsKey: {appCheckpoint{}, appRow{}, deployment.Bindings{}, services.Authority{}}, VolumesKey: {volumeCheckpoint{}},
	ResourcesKey: {resourceRecord{}, tenancy.Networks{}, tenancy.Quotas{}}, NodeCleanupsKey: {NodeCleanupBook{}},
	MembersKey: {membership.Directory{}}, CatalogKey: {access.Catalog{}},
	// A transit permit names a tenant's networks as "tenant/name" strings,
	// which the create over the deleted row takes out.
	TransitPermitsKey: {TransitPermits{}}, VirtualAppsKey: {virtualAppsCheckpoint{}}, VPNAddressesKey: {vpnAddressesCheckpoint{}},
}

func TestEveryTenantFieldHasADecision(t *testing.T) {
	found := map[string]bool{}
	for _, book := range books {
		types, ok := tenantBookTypes[book.Key]
		if !ok {
			t.Error("book without its types in tenantBookTypes:", book.Key)
		}
		for _, v := range types {
			var out []string
			walkTenantFields(reflect.TypeOf(v), map[reflect.Type]bool{}, &out)
			for _, path := range out {
				found[reflect.TypeOf(v).String()+" "+path] = true
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(found)) {
		if tenantFields[path] == "" {
			t.Error("no decision for a tenant field:", path)
		}
	}
	for path := range tenantFields {
		if !found[path] {
			t.Error("a listed field no longer exists:", path)
		}
	}
}

func walkTenantFields(t reflect.Type, seen map[reflect.Type]bool, out *[]string) {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		walkTenantFields(t.Elem(), seen, out)
	case reflect.Struct:
		if seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			f := t.Field(i)
			name := t.Name() + "." + f.Name
			if strings.Contains(strings.ToLower(f.Name), "tenant") || f.Name == "Realm" {
				*out = append(*out, name)
			}
			if f.Type.Kind() == reflect.Map && f.Type.Key().Kind() == reflect.String {
				*out = append(*out, name+"{}")
			}
			walkTenantFields(f.Type, seen, out)
		}
	}
}
