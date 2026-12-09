// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"sync"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// TrialChecker is the Checker name of a trial run's request.
const TrialChecker = "trial"

// TrialResult is one trial run: the script's result, how long it took and
// what it wrote to the console (cut at the tenant's OutputBytes).
type TrialResult struct {
	Result           contract.Result
	DurationMS       int64
	Console          []byte
	ConsoleTruncated bool
}

// RunTrial runs source once against probe under the tenant's current
// policy, exactly as a check would run: the same node JavaScript budget,
// timeout, memory, output and probe capability limits. It records nothing
// and acts on nothing: the caller only reports the result
// (devel/proposals/lifecycle-js-quickjs.md, 시험 실행). request carries the
// Task target; its deadline is capped at the policy's TimeoutMS.
func RunTrial(ctx context.Context, source []byte, request contract.Request, policy TenantPolicy, probe contract.Probe) (TrialResult, error) {
	out := TrialResult{Result: contract.Result{Schema: contract.Schema, Status: contract.Unknown, Reason: "invalid-check"}}
	if ctx == nil || probe == nil || policy.Validate() != nil || !policy.Enabled || request.Tenant != policy.Tenant || request.Checker != TrialChecker || ValidateRequest(request) != nil {
		return out, ErrContract
	}
	if len(source) == 0 || uint64(len(source)) > policy.SourceBytes {
		out.Result.Reason = "source-too-large"
		return out, ErrJavaScript
	}
	if limit := time.Now().Add(time.Duration(policy.Execution.TimeoutMS) * time.Millisecond).UnixMilli(); request.DeadlineUnixMilli > limit {
		request.DeadlineUnixMilli = limit
	}
	guarded, err := GuardProbe(ctx, request, policy, probe)
	if err != nil {
		return out, err
	}
	console := &trialConsole{}
	started := time.Now()
	result, runErr := evaluateJavaScript(ctx, source, request, policy.Execution, guarded, console)
	out.DurationMS = time.Since(started).Milliseconds()
	out.Console = console.bytes()
	if ValidateResult(result) != nil {
		result = contract.Result{Schema: contract.Schema, Status: contract.Unknown, Reason: "check-error"}
	}
	// The run's own writer stops at OutputBytes and fails the run there.
	out.ConsoleTruncated = result.Reason == "output-exceeded"
	out.Result = result
	return out, runErr
}

// trialConsole keeps what reached the run's diagnostic writer, which already
// stops at the tenant's OutputBytes.
type trialConsole struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *trialConsole) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *trialConsole) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}
