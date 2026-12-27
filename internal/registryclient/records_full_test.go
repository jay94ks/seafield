// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"testing"

	registrytransport "github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestRecordsFullIsOnlyAnUploadAnswer(t *testing.T) {
	full := &registrytransport.Error{StatusCode: 500, Errors: []registrytransport.Diagnostic{{Message: "the registry holds 8 " + RecordsFullMessage}}}
	if got := ResultCode(sanitizeUpload(full)); got != "RECORDS_FULL" {
		t.Fatal(got)
	}
	// The same body on a read is named by its status.
	if got := ResultCode(full); got != "UNAVAILABLE" {
		t.Fatal(got)
	}
	full.StatusCode = 429
	if got := ResultCode(full); got != "RATE_LIMITED" {
		t.Fatal(got)
	}
	if (PullOutcome{Stage: "resolve", Code: "RECORDS_FULL"}).Valid() {
		t.Fatal("a pull outcome took the upload code")
	}
}
