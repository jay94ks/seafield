// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"strings"
)

// InputsRefusal is ErrInputs that also says which check refused. Its text and
// its errors.Is identity are ErrInputs'; only the stage is new, so a caller
// that only compares against ErrInputs behaves as before and a person can be
// told the reason.
type InputsRefusal struct{ Stage string }

func (e *InputsRefusal) Error() string        { return ErrInputs.Error() }
func (e *InputsRefusal) Is(target error) bool { return target == ErrInputs }

// refuseInputs is ErrInputs naming the check that refused. stage is a short
// lowercase word list, such as "decode input-kind".
func refuseInputs(stage string) error { return &InputsRefusal{Stage: stage} }

// InputsRefusalCode is the symbolic code of an ErrInputs refusal: the stage
// upper-cased with "_" for separators ("INPUTS_DECODE_INPUT_KIND"), or
// INPUTS_CONFLICT when the error names none. ok is false for any other error.
func InputsRefusalCode(err error) (string, bool) {
	if !errors.Is(err, ErrInputs) {
		return "", false
	}
	var r *InputsRefusal
	if !errors.As(err, &r) || r.Stage == "" {
		return "INPUTS_CONFLICT", true
	}
	code := "INPUTS_" + strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z':
			return c - 'a' + 'A'
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			return c
		}
		return '_'
	}, r.Stage)
	if len(code) > 64 {
		code = code[:64]
	}
	return code, true
}

// stageInputs names the check on a bare ErrInputs; any other error, and one
// that already names its check, passes through unchanged.
func stageInputs(err error, stage string) error {
	var r *InputsRefusal
	if err == ErrInputs && !errors.As(err, &r) {
		return refuseInputs(stage)
	}
	return err
}
