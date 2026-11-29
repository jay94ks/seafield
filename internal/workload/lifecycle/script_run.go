// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// RunScript reads the store's verified JavaScript source and runs it once in
// a fresh QuickJS runtime. The caller supplies current tenant/Task authority
// and retains its Probe until all calls are closed. This function reports a
// script result; it does not publish or execute a container-control decision.
func (m *SourceStore) RunScript(ctx context.Context, descriptor SourceDescriptor, policy TenantPolicy, request contract.Request, probe contract.Probe, authorize func(context.Context) error, diagnostic io.Writer, beforeExecute ...func(context.Context) error) (contract.Result, error) {
	unknown := func(reason string) contract.Result {
		return contract.Result{Schema: contract.Schema, Status: contract.Unknown, Reason: reason}
	}
	if m == nil || ctx == nil || authorize == nil || probe == nil || len(beforeExecute) > 1 || len(beforeExecute) == 1 && beforeExecute[0] == nil || ValidateRequest(request) != nil || descriptor.Validate() != nil || policy.Validate() != nil || request.Tenant != descriptor.Tenant || request.Cluster != hex.EncodeToString(m.identity.Cluster[:]) {
		return unknown("invalid-check"), ErrJavaScript
	}
	request, descriptor, policy = ownRequest(request), descriptor.Clone(), policy.Clone()
	digest := descriptor.ContentDigest()
	if request.SourceDigest != hex.EncodeToString(digest[:]) || !policy.AllowsDescriptor(descriptor) {
		return unknown("invalid-check"), ErrJavaScript
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(request.DeadlineUnixMilli))
	defer cancel()
	if err := authorize(ctx); err != nil {
		return unknown("check-not-authorized"), err
	}
	source, err := m.Read(ctx, descriptor)
	if err != nil {
		return unknown("source-unavailable"), err
	}
	defer clear(source)
	// Source reading and final acceptance always use authorize. A caller
	// may select a current local check inside an already admitted read run.
	executionAuthority := authorize
	if len(beforeExecute) == 1 {
		executionAuthority = beforeExecute[0]
	}
	if err = executionAuthority(ctx); err != nil {
		return unknown("check-not-authorized"), err
	}
	guarded, err := GuardProbe(ctx, request, policy, probe)
	if err != nil {
		return unknown("invalid-check"), err
	}
	result, runErr := evaluateJavaScript(ctx, source, request, policy.Execution, guarded, diagnostic)
	if err = authorize(ctx); err != nil {
		// Probe side effects may already have occurred. Keep the original
		// run ID and let the caller record Unknown instead of rerunning it.
		return unknown("check-authority-changed"), errors.Join(runErr, err)
	}
	if runErr != nil || ctx.Err() != nil {
		if ValidateResult(result) == nil && result.Status == contract.Unknown {
			return result, errors.Join(runErr, ctx.Err())
		}
		return unknown("check-error"), errors.Join(runErr, ctx.Err())
	}
	return result, nil
}

// checkerDiagnostic bounds a script's console output. The first write over
// the limit fails the run; nothing after it reaches the caller's writer.
type checkerDiagnostic struct {
	mu        sync.Mutex
	out       io.Writer
	remaining int
	failed    bool
}

func (w *checkerDiagnostic) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(p) > w.remaining || w.failed {
		w.failed = true
		return 0, ErrJavaScript
	}
	n, err := w.out.Write(p)
	w.remaining -= n
	if err != nil || n != len(p) {
		w.failed = true
	}
	return n, err
}
func (w *checkerDiagnostic) exceeded() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.failed }
