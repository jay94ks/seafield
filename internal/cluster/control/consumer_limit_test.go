// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"testing"
)

func TestConsumerLimitErrorNamesTheLimit(t *testing.T) {
	for err, want := range map[*ConsumerLimitError]string{
		{Node: "n1", Needed: 9, Limit: 8}:                 "network connections on n1: 9 needed, node limit 8 (CONSUMER_NODE_LIMIT); a system administrator raises it with 'sfcli node quota set n1 --consumers N'",
		{Tenant: "shop", Node: "n1", Needed: 5, Limit: 4}: "network connections on n1: 5 needed, tenant shop limit 4 (CONSUMER_TENANT_LIMIT); a system administrator raises it with 'sfcli tenant quota set shop n1 --cpu C --memory M --consumers N'",
	} {
		if err.Error() != want || !errors.Is(err, ErrCatalog) {
			t.Fatal(err)
		}
	}
}
