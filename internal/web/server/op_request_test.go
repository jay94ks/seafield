// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/vps"
)

func TestMaskSealed(t *testing.T) {
	cred := &vps.SealedCredential{}
	raw, err := json.Marshal(control.ProviderAccountPut{Name: "main", Vendor: "vultr", Features: []string{"vps"}, Credential: cred, TokenExpires: 12})
	if err != nil {
		t.Fatal(err)
	}
	got := string(maskSealed(raw))
	if !strings.Contains(got, `"Credential":"(가림)"`) || !strings.Contains(got, `"Name":"main"`) || !strings.Contains(got, `"TokenExpires":12`) {
		t.Fatal(got)
	}
	got = string(maskSealed(json.RawMessage(`{"Values":[{"Sealed":"YWJj","Name":"a"}],"SealedKey":"eHl6","ProviderCredential":"cHJvdg","ClientSecret":"c2Vj","Expected":18446744073709551615}`)))
	if strings.Contains(got, "YWJj") || strings.Contains(got, "eHl6") || strings.Contains(got, "cHJvdg") || strings.Contains(got, "c2Vj") || !strings.Contains(got, "18446744073709551615") {
		t.Fatal(got)
	}
}
