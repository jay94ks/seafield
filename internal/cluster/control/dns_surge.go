// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"

	"github.com/jay94ks/seafield/internal/network/services"
)

// surgeServingNames adds, for every Task name, the older generation's address
// that the book still holds for the same endpoint: a surged original keeps
// running beside its successor until it is retired. The committed DNS group
// is not changed; this is serving material only. AppDNSUnavailable then
// serves exactly one of the two (the successor once it is available,
// otherwise the original). An address whose retirement has started is never
// added: the answer must not reference a fenced allocation.
func surgeServingNames(a services.Authority, names []services.DNSName) []services.DNSName {
	book := a.AddressBook()
	var out []services.DNSName
	seen := map[services.DNSName]bool{}
	for _, n := range names {
		seen[n] = true
	}
	for _, n := range names {
		if parts := strings.Split(n.Endpoint, "/"); len(parts) != 9 || parts[0] != "workload" || parts[1] != "task" {
			continue
		}
		older, held := book.Older(n.Endpoint, n.Generation)
		if !held {
			continue
		}
		if _, retiring := a.AddressRetirement(older); retiring {
			continue
		}
		extra := services.DNSName{Name: n.Name, Endpoint: n.Endpoint, Generation: older.Generation}
		if !seen[extra] {
			seen[extra] = true
			out = append(out, extra)
		}
	}
	if len(out) == 0 {
		return names
	}
	return append(append([]services.DNSName(nil), names...), out...)
}
