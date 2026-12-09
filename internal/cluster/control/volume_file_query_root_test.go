// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

// A list names the volume root with an empty path; other operations never do.
func TestVolumeFileListMayNameTheRoot(t *testing.T) {
	list := VolumeFileQuery{Volume: "data", Method: "volume-file-list"}
	if !list.Valid(false) {
		t.Fatal("root list refused")
	}
	for _, method := range []string{"volume-file-get", "volume-file-delete"} {
		q := list
		q.Method, q.MaxBytes = method, 1024
		if q.Valid(false) {
			t.Fatal("empty path accepted for", method)
		}
	}
	after := list
	after.After = "a/b"
	if !after.Valid(false) {
		t.Fatal("root list continuation refused")
	}
}
