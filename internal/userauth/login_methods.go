// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var (
	_ = defineSessionless(api.ServerVersionMethod)
	_ = defineSessionless(api.ChallengeMethod)
	_ = defineSessionless(api.LoginMethod)
	_ = defineSessionless(api.CredentialChallengeMethod)
	_ = defineSessionless(api.CredentialLoginMethod)
	_ = defineSessionless(api.RecoveryChallengeMethod)
	_ = defineSessionless(api.RecoveryAnswerMethod)
	_ = defineSessionless(api.RecoveryApproveMethod)
)

// sessionlessRequest is a request for m with Params p.
func sessionlessRequest[P, R any](m api.Method[P, R], p P) ([]byte, error) {
	params, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	defer clear(params)
	return requestBody(Request{Method: m.Name, Params: params})
}

// paramsOf decodes r's Params as m's request, when r carries exactly them.
func paramsOf[P, R any](r Request, m api.Method[P, R]) (P, bool) {
	var zero P
	if r.Method != m.Name {
		return zero, false
	}
	rule, typed, ok := r.typedMethod()
	if !typed || !ok {
		return zero, false
	}
	p, _ := rule.decode(r.Params)
	v, ok := p.(P)
	return v, ok
}

// sessionlessReply is an "ok" reply carrying v.
func sessionlessReply(v any) Reply {
	data, err := json.Marshal(v)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	return Reply{Schema: 1, Code: "ok", Data: data}
}

// replyData decodes an "ok" reply's Data strictly.
func replyData[T any](reply Reply) (T, bool) {
	var v T
	return v, len(reply.Data) != 0 && lenient(reply.Data, &v) == nil
}
