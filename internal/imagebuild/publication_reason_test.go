// SPDX-License-Identifier: Apache-2.0

package imagebuild

import "testing"

func TestPublicationFailureCarriesReason(t *testing.T) {
	p := NativePublication{Tags: []NativePublishTag{{Target: "reg.example/app:1", Started: true, Code: "UNAVAILABLE", At: 1, Reason: "PUT https://reg.example/v2/app/blobs/uploads/?token=x: 500"}}}
	r, closed := p.result(JobSpec{})
	if !closed || r.Code != "STORAGE_UNAVAILABLE" || r.Reason != "pushing reg.example/app:1: UNAVAILABLE: PUT https://reg.example/v2/app/blobs/uploads/ 500" {
		t.Fatalf("%v %+v", closed, r)
	}
	if !r.Valid(JobSpec{}) {
		t.Fatal("reason result not valid")
	}
}
