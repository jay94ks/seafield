// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"strings"
	"testing"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func trialPolicy() TenantPolicy {
	return TenantPolicy{Tenant: "acme", Revision: 1, Enabled: true, SourceBytes: 4 << 10,
		Execution: ExecutionPolicy{MaxConcurrent: 2, TimeoutMS: 2000, MemoryBytes: 32 << 20, OutputBytes: 64, ProbeBytes: 64 << 10, Capabilities: []string{"healthz"}}}
}

func trialRequest() contract.Request {
	r := jsTestRequest(time.Hour) // the policy's TimeoutMS caps it
	r.Checker = TrialChecker
	return r
}

// A trial runs like a check: probes pass through the tenant's capabilities,
// the console comes back, and output past OutputBytes is the run's failure
// with a cut console.
func TestRunTrial(t *testing.T) {
	ctx := context.Background()
	out, err := RunTrial(ctx, []byte(`export default async function check(req, probe) {
  console.log("try", req.phase);
  const h = await probe.healthz({ service: "web", port: 8080, path: "/healthz", expect: [200] });
  return { status: h.match ? "pass" : "fail" };
}`), trialRequest(), trialPolicy(), &jsFakeProbe{})
	if err != nil || out.Result.Status != contract.Pass || !strings.Contains(string(out.Console), "try readiness") || out.ConsoleTruncated {
		t.Fatalf("trial %+v %q %v", out, out.Console, err)
	}

	// exec is not one of the tenant's capabilities.
	out, _ = RunTrial(ctx, []byte(`export default async function check(req, probe) {
  try { await probe.exec({ service: "web", argv: ["true"] }); } catch (e) { return { status: "fail", reason: "denied" }; }
  return { status: "pass" };
}`), trialRequest(), trialPolicy(), &jsFakeProbe{})
	if out.Result.Status != contract.Fail {
		t.Fatalf("capability %+v", out)
	}

	out, err = RunTrial(ctx, []byte(`export default async function check() { console.log("x".repeat(200)); return { status: "pass" }; }`), trialRequest(), trialPolicy(), &jsFakeProbe{})
	if err == nil || out.Result.Status != contract.Unknown || !out.ConsoleTruncated || len(out.Console) > 64 {
		t.Fatalf("output %+v %v", out, err)
	}

	start := time.Now()
	out, err = RunTrial(ctx, []byte(`export default async function check() { for (;;) {} }`), trialRequest(), trialPolicy(), &jsFakeProbe{})
	if err == nil || out.Result.Status != contract.Unknown || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout %+v %v %s", out, err, time.Since(start))
	}

	big := []byte("export default async function check() { return { status: \"pass\" }; }" + strings.Repeat(" ", 5<<10))
	if out, err = RunTrial(ctx, big, trialRequest(), trialPolicy(), &jsFakeProbe{}); err == nil || out.Result.Reason != "source-too-large" {
		t.Fatalf("size %+v %v", out, err)
	}
	r := trialRequest()
	r.Checker = "ready"
	if _, err = RunTrial(ctx, big[:60], r, trialPolicy(), &jsFakeProbe{}); err == nil {
		t.Fatal("a non-trial request ran")
	}
}
