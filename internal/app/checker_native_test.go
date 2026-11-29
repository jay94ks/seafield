// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
	"gopkg.in/yaml.v3"
)

func TestL1ManagedAppInterpretedCheckersCLIAndRestart(t *testing.T) {
	runManagedAppOwner(t, true, true, true, true, managedAppChecker, true, false, false)
}

const managedCheckerEndpointSource = `export default async function check(req, probe) {
  const r = await probe.healthz({ service: "web", port: 8080, path: "/readyz", method: "GET", expect: [200], maxBytes: 4096 });
  if (!r.match) return { status: "fail", reason: "endpoint-not-ready" };
  return { status: "pass", reason: "endpoint-ready" };
}
`

func prepareManagedCheckerApp(t *testing.T, ctx context.Context, r *Runtime, root string, document []byte, change func(string, string, uint64, any)) []byte {
	t.Helper()
	input, err := deployment.ParseApp(document)
	if err != nil {
		t.Fatal(err)
	}
	policy := checker.TenantPolicy{Tenant: "tenant", Enabled: true, SourceBytes: checker.MaxScriptBytes, Execution: checker.ExecutionPolicy{MaxConcurrent: 1, TimeoutMS: 5000, MemoryBytes: 64 << 20, OutputBytes: 4096, ProbeBytes: 4096, Capabilities: []string{"connect", "dependency", "exec", "file", "healthz"}}}
	change("checker-native-policy", "set-lifecycle-policy", 0, policy)
	want := sha256.Sum256([]byte("volume-original"))
	fileSource := fmt.Sprintf(`export default async function check(req, probe) {
  const r = await probe.file({ service: "web", path: "/data/marker", kind: "regular", digest: "%x", maxBytes: 4096 });
  if (!r.exists || !r.match) return { status: "fail", reason: "file-not-ready" };
  return { status: "pass", reason: "file-ready" };
}
`, want)
	if err = os.WriteFile(filepath.Join(root, "checker-native-file.js"), []byte(fileSource), 0600); err != nil {
		t.Fatal(err)
	}
	input.Sfc.Lifecycle = &deployment.LifecycleDeclaration{Scripts: map[string]checker.Script{
		"endpoint": {Source: managedCheckerEndpointSource},
		"marker":   {Ref: &checker.NamedReference{Name: "native-file", Revision: 1}},
	}, Checks: []deployment.LifecycleCheck{{ID: "app-ready", Phase: contract.Readiness, Interval: "1s", Timeout: "3s", LifecycleTemplate: deployment.LifecycleTemplate{Builtin: "depends_on", Parameters: deployment.LifecycleParameters(`{"services":["web"],"condition":"service_healthy"}`)}}}}
	retries := uint32(1)
	service := input.Services["web"]
	service.Sfc.Lifecycle = &deployment.ServiceLifecycle{Checks: []deployment.LifecycleCheck{
		{ID: "marker", Phase: contract.Readiness, Interval: "1s", Timeout: "3s", LifecycleTemplate: deployment.LifecycleTemplate{Script: "marker"}},
		{ID: "alive", Phase: contract.Liveness, Interval: "1s", Timeout: "3s", Retries: &retries, LifecycleTemplate: deployment.LifecycleTemplate{Script: "endpoint"}, Actions: &checker.ActionPolicy{OnDead: checker.RestartContainer}},
		{ID: "shutdown", Phase: contract.Shutdown, Interval: "1s", Timeout: "3s", LifecycleTemplate: deployment.LifecycleTemplate{Script: "marker"}},
	}}
	input.Services["web"] = service
	encoded, err := yaml.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func mustCheckerView(t *testing.T, ctx context.Context, r *Runtime) cluster.View {
	t.Helper()
	v, err := r.Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Called after the SAME real CLI's login and before its compose up. Sources
// are real CLI staging/registration; fixtures do not invent signed SourceFacts.
func prepareManagedCheckerCLI(t *testing.T, root string, document []byte, call func(int, ...string) []byte) {
	t.Helper()
	input, err := deployment.ParseApp(document)
	if err != nil {
		t.Fatal(err)
	}
	program, _, err := input.LifecycleProgram()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]uint64{}
	for _, script := range program.Scripts {
		if script.Ref != nil {
			names[script.Ref.Name] = script.Ref.Revision
		}
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		call(0, "lifecycle", "script", "put", name, "--tenant", input.Sfc.Tenant, "-f", filepath.Join(root, "checker-"+name+".js"), "--if-revision", "0", "--id", "native-"+name)
		call(0, "lifecycle", "script", "show", name, "--tenant", input.Sfc.Tenant, "--revision", fmt.Sprint(names[name]))
	}
}

func verifyManagedCheckerApp(t *testing.T, ctx context.Context, r *Runtime, p control.Policy, read func() cluster.View, wait func(string, func() bool), exerciseRestart bool) {
	t.Helper()
	task := deployment.ResourceKey("task", "tenant", "app", "web")
	var first deployment.Observation
	wait("actual app/checker healthy", func() bool {
		apps, err := p.Apps(read().State)
		if err != nil {
			t.Fatal(err)
		}
		execution, _ := apps.Execution("tenant", "app")
		stage, _ := execution.Stage(task)
		if stage.Observation == nil || !stage.Observation.Healthy || stage.Observation.AppChecks == nil || stage.Observation.AppChecks.Status != contract.Pass {
			return false
		}
		first = *stage.Observation
		return true
	})
	if first.StartedAt <= 0 {
		t.Fatal("checker has no actual native start witness")
	}
	if !exerciseRestart {
		// The single-owner run already exercises this exact local policy
		// restart. Keep the two-owner budget for remote probes, DB recovery
		// and both owners' cache reclamation.
		return
	}
	// The backend exposes a fixture-only readiness toggle. Docker is still
	// Running while the script returns fail, so the app policy must Stop/Start.
	target, err := r.workload.ProbeTarget(ctx, task, first.Generation, first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target.IPv4.String()+":8080/readiness-state?ready=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second}
	defer httpClient.CloseIdleConnections()
	response, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, drainErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if response.StatusCode != http.StatusNoContent || drainErr != nil || closeErr != nil {
		t.Fatal("fixture toggle failed", drainErr, closeErr)
	}
	wait("same Task/native policy restart and app recovery", func() bool {
		apps, err := p.Apps(read().State)
		if err != nil {
			t.Fatal(err)
		}
		execution, _ := apps.Execution("tenant", "app")
		stage, _ := execution.Stage(task)
		o := stage.Observation
		if o == nil || o.Restart == nil || o.StartedAt <= first.StartedAt || !o.Healthy || o.AppChecks == nil || o.AppChecks.Status != contract.Pass {
			return false
		}
		if o.Native != first.Native || o.Generation != first.Generation || o.Revision != first.Revision || o.Restart.Control.Phase != checker.ControlCompleted {
			t.Fatal("restart replaced original Task/native")
		}
		return true
	})
}

func verifyManagedCheckerRetirement(t *testing.T, r *Runtime, p control.Policy, read func() cluster.View, change func(string, string, uint64, any), wait func(string, func() bool), publicReads func(bool, bool), peers ...*Runtime) {
	t.Helper()
	rows, err := r.reports.ScanBounded(checkerObservationPrefix, maxCheckerObservationSlots, maxCheckerObservationTotal)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 4 {
		t.Fatal("missing service/app checker observations")
	}
	for _, raw := range rows {
		point, err := schema.Decode[checkerObservation](raw)
		if err != nil || point.validate(r.controlPolicy.Cluster, r.Identity.Public) != nil || point.Checkpoint.Active != nil || !point.Checkpoint.Retire || !point.remoteCallsClosed() {
			t.Fatal("retired Task lost checker closure", err)
		}
	}
	book, err := p.Lifecycles(read().State)
	if err != nil {
		t.Fatal(err)
	}
	if !book.Quiescent() {
		t.Fatal("retirement retained script consumers")
	}
	// The source/cache remain tenant-owned; app down does not delete them.
	if script, ok := book.Script("tenant", "native-file"); !ok || len(script.Versions) != 1 || script.Versions[0].Revision != 1 || script.Versions[0].Deleted {
		t.Fatal("app down deleted tenant named script")
	}
	// Deleting the tenant registration is a separate explicit management action.
	// The periodic owner collector must then delete actual blob values while
	// keeping original observation metadata for recovery.
	selection := control.LifecycleScriptSelection{Tenant: "tenant", Name: "native-file", Revision: 1}
	if publicReads != nil {
		publicReads(false, false) // original down returned all actual app uses
	}
	change("native-file-retire", "retire-lifecycle-script", 1, selection)
	if publicReads != nil {
		publicReads(true, false)
	}
	change("native-file-delete", "delete-lifecycle-script", 2, selection)
	if publicReads != nil {
		publicReads(true, true)
	}
	wait("automatic source byte reclamation", func() bool {
		for _, node := range append([]*Runtime{r}, peers...) {
			for _, prefix := range []string{"checker/source/data/"} {
				sizes, err := node.reports.SizesBounded(prefix, 4096, 4096*256)
				if err != nil {
					t.Fatal(err)
				}
				if len(sizes) != 0 {
					return false
				}
			}
		}
		return true
	})
}
