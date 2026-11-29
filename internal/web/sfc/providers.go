// SPDX-License-Identifier: Apache-2.0

package sfc

// External provider account actions (devel/design/provider-accounts.md).
// Expected is the provider accounts' RootRevision (QueryProviderAccounts)
// and the root is Whoami.Roots[ProviderAccountsKey].
//
//   - put-provider-account: control.ProviderAccountPut (a new account or a
//     new key carries the sealed Credential from SealProviderCredential)
//   - remove-provider-account: control.ProviderAccountSelection
//   - mark-provider-use, unmark-provider-use: control.ProviderUse (the web's
//     own uses of a DNS or ACME account, so it is not removed under it)
const (
	ActionPutProviderAccount    = "put-provider-account"
	ActionRemoveProviderAccount = "remove-provider-account"
	ActionMarkProviderUse       = "mark-provider-use"
	ActionUnmarkProviderUse     = "unmark-provider-use"
)
