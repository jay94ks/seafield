// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestManagedDNSProjectionIsSkippedWhileItReadsTheSame(t *testing.T) {
	var r Runtime
	computed, due, failing := 0, 0, false
	run := func(read dnsProjected) {
		t.Helper()
		got, err := r.dnsUpdates(read, func() ([]control.NetworkDNSProgress, error) {
			computed++
			if failing {
				return nil, errors.New("unread")
			}
			return make([]control.NetworkDNSProgress, due), nil
		})
		if (err != nil) != failing || !failing && len(got) != due {
			t.Fatal(len(got), err)
		}
	}
	read := dnsProjected{epoch: 1}
	run(read)
	run(read)
	if computed != 1 {
		t.Fatal("an unchanged state was projected again", computed)
	}
	// Anything it reads being different projects again, and a report that is
	// due or a failed read is never remembered.
	due = 1
	run(dnsProjected{epoch: 2})
	run(dnsProjected{epoch: 2})
	due, failing = 0, true
	run(dnsProjected{epoch: 2, leaving: true})
	run(dnsProjected{epoch: 2, leaving: true})
	if computed != 5 {
		t.Fatal("a due report or a failure was remembered", computed)
	}
}
