// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

type opRequestView struct {
	RequestID string          `json:"requestId"`
	At        int64           `json:"at"`
	Action    string          `json:"action"`
	Principal string          `json:"principal"`
	Expected  uint64          `json:"expected"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// GET /ops/{id}/request: what the caller's own operation asked for, read from
// the stored original. The session and the signature are left out, and sealed
// credentials and secret values are masked.
func (s *Server) handleOpRequest(w http.ResponseWriter, r *http.Request, ws *webSession) {
	o := s.loadOp(w, r, ws)
	if o == nil {
		return
	}
	op, err := sfc.DecodeOperation(sfc.SignedOp(o.Signed))
	if err != nil || op.Change.Action == "" {
		writeError(w, http.StatusNotFound, "no-request", "this operation has no stored request")
		return
	}
	writeJSON(w, http.StatusOK, opRequestView{RequestID: op.RequestID, At: op.At, Action: op.Change.Action,
		Principal: op.Change.Principal, Expected: op.Change.Expected, Payload: maskSealed(op.Change.Payload)})
}

const masked = "(가림)"

// maskSealed replaces every credential, password and sealed value in a
// payload. A payload that is not JSON is dropped whole.
func maskSealed(payload json.RawMessage) json.RawMessage {
	if len(payload) == 0 {
		return payload
	}
	d := json.NewDecoder(strings.NewReader(string(payload)))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return json.RawMessage(`"` + masked + `"`)
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if sealedField(k) && e != nil {
					x[k] = masked
					continue
				}
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	out, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`"` + masked + `"`)
	}
	return out
}

func sealedField(name string) bool {
	switch n := strings.ToLower(name); n {
	case "credential", "password", "secretkey", "accesskey", "accountkey", "token", "envelope", "envelopes", "verifier":
		return true
	default:
		return strings.HasPrefix(n, "sealed") || strings.HasSuffix(n, "credential") || strings.HasSuffix(n, "secret")
	}
}
