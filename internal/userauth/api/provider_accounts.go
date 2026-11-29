// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ProviderAccountsReply is the external provider accounts and the root
// revision put/remove-provider-account and the use marks pin.
type ProviderAccountsReply struct {
	Page         control.ProviderAccountsPage
	RootRevision uint64
}

// ProviderAccountsMethod reads the provider accounts (system
// administrators; devel/design/provider-accounts.md).
var ProviderAccountsMethod = Method[control.ProviderAccountsQuery, ProviderAccountsReply]{Name: "provider-accounts"}
