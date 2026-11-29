// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

const MaxSourceDiagnostics = 32

var ErrSource = errors.New("lifecycle source rejected")

type SourceDiagnostic struct {
	Line, Column int
	Message      string
}

func (d SourceDiagnostic) Valid() bool {
	return d.Line >= 0 && d.Column >= 0 && (d.Line == 0) == (d.Column == 0) && len(d.Message) > 0 && len(d.Message) <= 1024 && utf8.ValidString(d.Message) && !strings.ContainsAny(d.Message, "\x00\r\n")
}

type sourceDiagnosticError struct{ diagnostic SourceDiagnostic }

func (e sourceDiagnosticError) Error() string { return "lifecycle source rejected" }
func (e sourceDiagnosticError) Unwrap() error { return ErrSource }
func sourceDiagnostic(line, column int, message string) error {
	if len(message) > 1024 {
		message = message[:1024]
		for !utf8.ValidString(message) {
			message = message[:len(message)-1]
		}
	}
	message = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return ' '
		}
		return r
	}, message)
	if line < 1 || column < 1 {
		line, column = 0, 0
	}
	return sourceDiagnosticError{SourceDiagnostic{line, column, message}}
}
func sourceDiagnostics(err error) []SourceDiagnostic {
	var diagnostic sourceDiagnosticError
	if errors.As(err, &diagnostic) {
		return []SourceDiagnostic{diagnostic.diagnostic}
	}
	return []SourceDiagnostic{{Message: "source does not satisfy the selected resolver policy or module lock"}}
}

// ValidateSource never stages a fact or calls the script's default export. It
// checks the JavaScript contract shape only: size, syntax, no imports and a
// default-exported function. Module top-level code runs once in an empty
// sandbox without probes, bounded in time and memory.
func (m *SourceStore) ValidateSource(ctx context.Context, d SourceDescriptor, data []byte, p TenantPolicy) ([]SourceDiagnostic, error) {
	if m == nil || m.editor == nil || ctx == nil || d.Validate() != nil || !p.AllowsDescriptor(d) || !validSourceBytes(d, data) {
		return nil, ErrSource
	}
	select {
	case m.editor <- struct{}{}:
		defer func() { <-m.editor }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	err := CheckJavaScript(ctx, data, MaxJavaScriptBytes)
	if err == nil {
		return nil, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var se *SourceError
	if errors.As(err, &se) {
		var d sourceDiagnosticError
		if errors.As(sourceDiagnostic(se.Line, se.Column, se.Message), &d) {
			return []SourceDiagnostic{d.diagnostic}, nil
		}
	}
	return []SourceDiagnostic{{Message: "source is not a valid lifecycle check script"}}, nil
}
