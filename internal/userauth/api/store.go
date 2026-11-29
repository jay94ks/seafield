// SPDX-License-Identifier: Apache-2.0

package api

func safeID(s string) bool {
	if len(s) < 1 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, v := range []byte(s) {
		if !(v >= 'a' && v <= 'z' || v >= '0' && v <= '9' || v == '-') {
			return false
		}
	}
	return true
}
