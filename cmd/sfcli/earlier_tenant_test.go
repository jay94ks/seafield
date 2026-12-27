// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestEarlierMark(t *testing.T) {
	since := map[string]int64{"gone": 10}
	if earlierMark(since, "gone", 9) == "" || earlierMark(since, "gone", 10) != "" || earlierMark(since, "other", 1) != "" || earlierMark(nil, "gone", 1) != "" {
		t.Fatal("mark")
	}
}
