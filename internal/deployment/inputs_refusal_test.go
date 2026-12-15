// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"testing"
)

func TestDecodeRefusalNamesItsCheckAndKeepsErrInputs(t *testing.T) {
	_, err := DecodeBlueprint([]byte("{}"))
	if !errors.Is(err, ErrInputs) || err.Error() != ErrInputs.Error() {
		t.Fatal("refusal changed its identity or text", err)
	}
	code, ok := InputsRefusalCode(err)
	if !ok || code != "INPUTS_DECODE_HEADER" {
		t.Fatal("refusal does not name the failed check", code, ok)
	}
	if code, ok = InputsRefusalCode(ErrInputs); !ok || code != "INPUTS_CONFLICT" {
		t.Fatal("bare ErrInputs has no generic code", code, ok)
	}
	if _, ok = InputsRefusalCode(errors.New("other")); ok {
		t.Fatal("unrelated error given an inputs code")
	}
	if !validCodeShape(code) {
		t.Fatal("code is not a valid symbolic code")
	}
}

func validCodeShape(c string) bool {
	if len(c) == 0 || len(c) > 64 {
		return false
	}
	for _, ch := range c {
		if ch != '_' && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}
