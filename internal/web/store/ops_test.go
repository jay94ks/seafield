// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// A record stored before the reason code existed decodes with an empty code,
// and an empty code is not written back.
func TestOpResultWithoutReasonCodeDecodesAndStaysOmitted(t *testing.T) {
	var r OpResult
	if err := json.Unmarshal([]byte(`{"found":true,"code":51,"index":4,"revision":3,"generation":1,"reason":"the stage has no applied command for that key"}`), &r); err != nil || r.ReasonCode != "" || r.Reason == "" {
		t.Fatal("old record", r, err)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "reasonCode") {
		t.Fatal("an empty code was written", string(raw))
	}
}
