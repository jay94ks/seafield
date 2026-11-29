// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/servicecall"
)

type ServiceCallInput struct {
	Length int
	Digest [32]byte
}

func (i ServiceCallInput) Valid() bool {
	return i.Length >= 0 && i.Length <= servicecall.MaxBody && i.Digest != ([32]byte{})
}

// ServiceCallQuery is the header of one service call: the call without its
// body, and the body's length and digest. The body follows as input frames
// after "continue"; the reply's Data is the servicecall.Result.
type ServiceCallQuery struct {
	Tenant string
	Call   servicecall.Request
	Input  ServiceCallInput
}

func (q ServiceCallQuery) Valid() bool {
	return q.Tenant != "" && q.Call.Valid() && q.Call.Body == nil && q.Input.Valid()
}

var ServiceCallMethod = Method[ServiceCallQuery, servicecall.Result]{Name: "service-call"}
