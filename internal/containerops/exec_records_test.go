// SPDX-License-Identifier: Apache-2.0

package containerops

import "testing"

func TestExecRecordsFullCode(t *testing.T) {
	for _, code := range []string{"exec-records-full:0", "exec-records-full:4096"} {
		if _, ok := ParseExecRecordsFull(code); !ok {
			t.Fatal(code)
		}
	}
	for _, code := range []string{"exec-records-full:", "exec-records-full:-1", "exec-records-full:01", "exec-records-full:1234567", "exec-records-full:x", "unavailable"} {
		if _, ok := ParseExecRecordsFull(code); ok {
			t.Fatal("accepted", code)
		}
	}
}
