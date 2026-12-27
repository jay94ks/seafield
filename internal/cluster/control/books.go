// SPDX-License-Identifier: Apache-2.0

package control

// books is the one list of Raft books that dispatch through the Book
// registry (book.go). A new book is one file declaring its Book value plus
// one line here. Every book's actions, authorization, node report admission,
// reduction and events go through its Book (R18 S3); the catalog keeps the
// unbooked actions (CommandKey's default) and its own checks.
var books = []Book{
	nodeShellBook,
	nodeHardwareBook,
	dnsUpstreamsBook,
	dnsRecordsBook,
	clusterFirewallBook,
	backupStoresBook,
	diagnosticsReadBook,
	rootGrantsBook,
	egressBook,
	providerAccountsBook,
	vpsBook,
	ownedVPSBook,
	volumeSharesBook,
	imageCacheBook,
	tunnelReconnectBook,
	compactBook,
	clusterBackupBook,
	importKeyBook,
	certRecordsBook,
	acmeResponderBook,
	portPermitsBook,
	transitPermitsBook,
	vpnAddressesBook,
	virtualAppsBook,
	credentialsBook,
	nodeSealsBook,
	ingressManagementBook,
	ingressTreeBook,
	ingressAppliedBook,
	appFactsBook,
	tombstonePurgeBook,
	standbyBook,
	imageBuildBook,
	registryMaintenanceBook,
	externalRegistriesBook,
	tenantRegistrySourcesBook,
	imageMergeBook,
	registriesBook,
	lifecycleBook,
	nodeStorageBook,
	vaultBook,
	appsBook,
	volumesBook,
	resourcesBook,
	nodeCleanupBook,
	membersBook,
	catalogBook,
}

// UserBookKeys are the keys of the books that take user actions: a user
// change signs the book's root revision, so whoami must report each.
func UserBookKeys() []string {
	var out []string
	for _, b := range books {
		if len(b.Actions) != 0 {
			out = append(out, b.Key)
		}
	}
	return out
}
