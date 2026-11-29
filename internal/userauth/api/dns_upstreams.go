// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// DNSUpstreamsMethod reads one upstream DNS level: the cluster, a tenant, or
// an app of a tenant, with what it inherits and the effective list
// (devel/design/upstream-dns-levels.md). Changes are the management change
// configure-dns-upstreams; an app changes through its app.yaml.
var DNSUpstreamsMethod = Method[control.DNSUpstreamsQuery, control.DNSUpstreamsView]{Name: "dns-upstreams"}

// DNSDenyImpactMethod counts the tenants and apps a new deny entry would
// drop an address for, for whoever may change that level.
var DNSDenyImpactMethod = Method[control.DNSDenyImpactQuery, control.DNSDenyImpactReply]{Name: "dns-deny-impact"}
