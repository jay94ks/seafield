// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func recoverMethod(method string) bool {
	return method == "lifecycle-source-recover" || method == "checker-source-recover"
}

// The lifecycle editor methods answer "continue" (stage) and the final reply
// with a LifecycleStageResult in Data; the checker methods answer the fact.
var (
	_ = defineRoute(api.LifecycleSourceStageMethod, false)
	_ = defineRoute(api.LifecycleSourceRecoverMethod, true)
	_ = defineRoute(api.CheckerSourceStageMethod, false)
	_ = defineRoute(api.CheckerSourceRecoverMethod, true)
)

// checkerStage is the request's decoded header when it is one of these
// methods in its typed shape.
func (r Request) checkerStage() (api.CheckerStageQuery, bool) {
	rule, typed, ok := r.typedMethod()
	if !typed || !ok {
		return api.CheckerStageQuery{}, false
	}
	p, _ := rule.decode(r.Params)
	q, is := p.(api.CheckerStageQuery)
	return q, is && q.ValidFor(r.Method)
}

// stageRequest is the wire request of method with q as Params.
func stageRequest(method string, q api.CheckerStageQuery) (Request, error) {
	params, err := json.Marshal(q)
	return Request{Method: method, Params: params}, err
}

// dataReply marshals v into a reply's Data.
func dataReply(code string, v any) Reply {
	data, err := json.Marshal(v)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	return Reply{Schema: 1, Code: code, Data: data}
}
