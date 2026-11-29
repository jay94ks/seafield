// SPDX-License-Identifier: Apache-2.0

package sfc

import "github.com/jay94ks/seafield/internal/cluster/control"

// ActionConfigureDNSUpstreams changes the cluster or one tenant's upstream
// DNS record: payload control.DNSUpstreamsChange, Expected the record's
// revision (devel/design/upstream-dns-levels.md).
const ActionConfigureDNSUpstreams = control.DNSUpstreamsAction
