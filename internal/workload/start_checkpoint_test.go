// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

type startRoundTrip func(*http.Request) (*http.Response, error)

func (f startRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type startBridge struct{ lease network.BridgeLease }

func (b startBridge) Acquire(context.Context, string, string, uint64) (network.BridgeLease, error) {
	return b.lease, nil
}
func (b startBridge) InspectConsumer(context.Context, string, string, uint64) (network.BridgeLease, error) {
	return b.lease, nil
}
func (b startBridge) ReturnConsumer(string, string, uint64) error { return nil }

type startFixture struct {
	engine         *engine.Client
	bridge         startBridge
	spec           ContainerSpec
	op             reconcile.Operation
	native         container.InspectResponse
	starts         int
	onStart        func() error
	startStatus    int // an engine error answer to Start, 0 for success
	onInspect      func() error
	stops, removes int
	onStop         func(*http.Request) error
	gone           bool
	lists          int
	listItems      []container.Summary
	// network connect/disconnect: the network ID from the path and body
	onConnect    func(network string, body []byte) error
	onDisconnect func(network string, body []byte) error
	// container update (resources): the request body
	onUpdate func(body []byte) error
	// container create, with the number of calls
	onCreate func() (status int, err error)
	creates  int
}

func makeStartFixture(t *testing.T) *startFixture {
	t.Helper()
	f := &startFixture{}
	f.spec = ContainerSpec{Schema: 1, Node: "owner", Image: "sha256:" + strings.Repeat("a", 64), Command: []string{"/job"}, Bridge: "bridge", BridgeGeneration: 1, IPv4: netip.MustParseAddr("192.0.2.2"), Memory: 32 << 20, NanoCPU: 100000000}
	raw, _ := json.Marshal(f.spec)
	f.op = reconcile.Operation{ID: 1, Kind: reconcile.Apply, Target: reconcile.Resource{Present: true, Generation: 1, Spec: string(raw)}, Phase: reconcile.Dispatched}
	f.engine = &engine.Client{Owner: "owner"}
	id, err := f.engine.Identity("container", "task", f.op.Target)
	if err != nil {
		t.Fatal(err)
	}
	f.bridge.lease = network.BridgeLease{NetworkID: "fixture-network", NetworkName: "fixture-bridge"}
	f.native = container.InspectResponse{ID: strings.Repeat("b", 64), Name: "/" + id.Name, Config: &container.Config{Image: f.spec.Image, Cmd: f.spec.Command, Labels: id.Labels}, HostConfig: &container.HostConfig{ReadonlyRootfs: true, NetworkMode: "fixture-network", RestartPolicy: container.RestartPolicy{Name: "no"}, Resources: container.Resources{Memory: f.spec.Memory, NanoCPUs: f.spec.NanoCPU}}, State: &container.State{Status: container.StateCreated}, NetworkSettings: &container.NetworkSettings{Networks: map[string]*dockernet.EndpointSettings{"fixture-bridge": {NetworkID: "fixture-network", IPAddress: f.spec.IPv4, IPAMConfig: &dockernet.EndpointIPAMConfig{IPv4Address: f.spec.IPv4}}}}}
	api, err := client.New(client.WithHost("http://fixture.invalid"), client.WithAPIVersion("1.52"), client.WithHTTPClient(&http.Client{Transport: startRoundTrip(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		var body []byte
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
			f.lists++
			body, _ = json.Marshal(f.listItems)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/"):
			body = []byte(`{"Id":"` + f.spec.Image + `","Config":{}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create") && f.onCreate != nil:
			f.creates++
			var err error
			if status, err = f.onCreate(); err != nil {
				return nil, err
			}
			body = []byte(`{"Id":"` + f.native.ID + `","Warnings":[]}`)
			if status >= 300 {
				body = []byte(`{"message":"create refused"}`)
			}
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/json"):
			if f.onInspect != nil {
				if err := f.onInspect(); err != nil {
					return nil, err
				}
			}
			if f.gone {
				status, body = http.StatusNotFound, []byte(`{"message":"original gone"}`)
			} else {
				body, _ = json.Marshal(f.native)
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			f.starts++
			if f.onStart != nil {
				if err := f.onStart(); err != nil {
					return nil, err
				}
			}
			status = http.StatusNoContent
			if f.startStatus != 0 {
				status, body = f.startStatus, []byte(`{"message":"runc create failed: container with given ID already exists"}`)
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
			f.stops++
			if f.onStop != nil {
				if err := f.onStop(r); err != nil {
					return nil, err
				}
			}
			status = http.StatusNoContent
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/networks/") && (strings.HasSuffix(r.URL.Path, "/connect") || strings.HasSuffix(r.URL.Path, "/disconnect")):
			parts := strings.Split(r.URL.Path, "/")
			networkID := parts[len(parts)-2]
			raw, _ := io.ReadAll(r.Body)
			hook := f.onConnect
			if strings.HasSuffix(r.URL.Path, "/disconnect") {
				hook = f.onDisconnect
			}
			if hook == nil {
				t.Errorf("unexpected native request: %s %s", r.Method, r.URL.Path)
				status = http.StatusInternalServerError
			} else if err := hook(networkID, raw); err != nil {
				return nil, err
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/update") && f.onUpdate != nil:
			raw, _ := io.ReadAll(r.Body)
			if err := f.onUpdate(raw); err != nil {
				return nil, err
			}
			body = []byte(`{"Warnings":null}`)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/"):
			f.removes++
			f.gone, status = true, http.StatusNoContent
		default:
			t.Errorf("unexpected native request: %s %s", r.Method, r.URL.Path)
			status = http.StatusInternalServerError
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	f.engine.API = api
	t.Cleanup(func() { _ = api.Close() })
	return f
}

func TestOriginalStartCheckpointSurvivesLostReplyAndDoesNotResendCreated(t *testing.T) {
	// The HTTP transport and Bridge are fixtures; the workload Manager, A2
	// checkpoint transaction and DB reopen are the actual product paths.
	for _, terminal := range []bool{false, true} {
		f := makeStartFixture(t)
		f.onStart = func() error {
			if terminal {
				f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-14T01:00:00Z", FinishedAt: "2026-11-14T01:00:01Z"}
			}
			return io.ErrUnexpectedEOF
		}
		path := filepath.Join(t.TempDir(), "workload.db")
		m, err := OpenManager(path, f.engine, f.bridge)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = m.Close() }()
		if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
			t.Fatal(err)
		}
		if err = m.Step(context.Background(), "task"); err == nil {
			t.Fatal("lost Start reply was silently retried or accepted")
		}
		record, err := m.View("task")
		if err != nil || record.Checkpoint == nil || record.Checkpoint.Operation != f.op.ID || record.Checkpoint.Target != f.op.Target || record.State.Pending == nil {
			t.Fatal("original Start dispatch was not retained", err)
		}
		var proof containerStart
		if json.Unmarshal(record.Checkpoint.Data, &proof) != nil || proof.Schema != 1 || proof.Native != f.native.ID {
			t.Fatal("wrong original immutable native checkpoint")
		}
		_ = m.Close()
		m, err = OpenManager(path, f.engine, f.bridge)
		if err != nil {
			t.Fatal(err)
		}
		err = m.Step(context.Background(), "task")
		if terminal && err != nil || !terminal && !errors.Is(err, reconcile.ErrPending) || f.starts != 1 {
			t.Fatal("Created/terminal recovery changed original dispatch", terminal, f.starts, err)
		}
		if terminal {
			status, err := m.Status(context.Background(), "task")
			if err != nil || status.Exit == nil || status.Exit.Code != 0 || status.Running {
				t.Fatal("positive original fast exit was lost", err)
			}
			f.native.ID = strings.Repeat("c", 64)
			if err = m.Step(context.Background(), "task"); !errors.Is(err, engine.ErrOwnership) {
				t.Fatal("checkpoint native was silently replaced", err)
			}
		}
	}
}

func TestStartIsNotSentWithoutSuccessfulOriginalCheckpointSave(t *testing.T) {
	f := makeStartFixture(t)
	d := &DockerDriver{Engine: f.engine, Network: f.bridge}
	denied := errors.New("checkpoint sync failed")
	called := false
	outcome, err := d.ExecuteCheckpoint(context.Background(), "task", f.op, func(raw []byte) error {
		called = true
		var proof containerStart
		if json.Unmarshal(raw, &proof) != nil || proof.Native != f.native.ID || f.starts != 0 {
			t.Fatal("Start before immutable original checkpoint")
		}
		return denied
	})
	if !called || !errors.Is(err, denied) || outcome != reconcile.EffectUnknown || f.starts != 0 {
		t.Fatal("Start escaped failed sync", outcome, f.starts, err)
	}
	if outcome, err = d.Recover(context.Background(), "task", f.op); outcome != reconcile.EffectUnknown || !errors.Is(err, reconcile.ErrPending) || f.starts != 0 {
		t.Fatal("Created recovery without original proof invented a fresh Start")
	}
}

// A check that fails between create and start leaves a created container and
// no Start checkpoint. The Task starts on a later step, also after a restart
// of the daemon, and only once; a retired one is removed without a Start.
func TestCreatedTaskStartsAfterACheckFailedBeforeItsStart(t *testing.T) {
	denied := errors.New("the check before the start failed")
	for _, c := range []struct{ reopen, retire bool }{{}, {reopen: true}, {retire: true}} {
		f := makeStartFixture(t)
		f.onStart = func() error {
			f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-14T01:00:00Z", FinishedAt: "2026-11-14T01:00:01Z"}
			return nil
		}
		fail := true
		authority := func(context.Context, string, reconcile.Operation) error {
			if fail {
				return denied
			}
			return nil
		}
		path := filepath.Join(t.TempDir(), "workload.db")
		open := func() *Manager {
			m, err := OpenManagerWithResources(path, f.engine, f.bridge, nil, nil, authority)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Close() })
			return m
		}
		m := open()
		if err := m.Desired("task", 1, 1, &f.spec, 4); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := m.Step(context.Background(), "task"); !errors.Is(err, denied) || f.starts != 0 {
				t.Fatal("the failed check did not hold the Start", f.starts, err)
			}
		}
		if r, err := m.View("task"); err != nil || r.Checkpoint != nil || r.State.Pending == nil {
			t.Fatal("not the state of a created, never started container", err)
		}
		if c.reopen {
			_ = m.Close()
			m = open()
		}
		fail = false
		if c.retire {
			if err := m.Desired("task", 2, 1, nil, 4); err != nil {
				t.Fatal(err)
			}
			if err := m.Step(context.Background(), "task"); err != nil || f.starts != 0 || f.removes != 1 {
				t.Fatal("a never started container was not removed", f.starts, f.removes, err)
			}
			continue
		}
		for range 2 {
			if err := m.Step(context.Background(), "task"); err != nil || f.starts != 1 {
				t.Fatal("the created container was not started exactly once", f.starts, err)
			}
		}
		if r, err := m.View("task"); err != nil || r.Checkpoint == nil || r.State.Pending != nil {
			t.Fatal("the Start left no checkpoint", err)
		}
	}
}

// A failed create leaves no container, or one whose answer was lost. Either
// way the Task runs in the end, started once. A container that is gone after
// its Start was sent is not created again.
func TestFailedCreateIsRepeatedUntilTheTaskRuns(t *testing.T) {
	for _, lost := range []bool{false, true} {
		f := makeStartFixture(t)
		f.bridge.lease.Spec.Pools = []network.Pool{{Prefix: netip.MustParsePrefix("192.0.2.0/24"), Gateway: netip.MustParseAddr("192.0.2.1")}}
		f.gone = true
		f.onStart = func() error {
			f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-14T01:00:00Z", FinishedAt: "2026-11-14T01:00:01Z"}
			return nil
		}
		f.onCreate = func() (int, error) {
			if f.creates < 3 {
				if lost && f.creates == 2 {
					f.gone = false
					return 0, errors.New("the answer was lost")
				}
				return http.StatusInternalServerError, nil
			}
			f.gone = false
			return http.StatusCreated, nil
		}
		m, err := OpenManagerWithResources(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge, nil, nil, func(context.Context, string, reconcile.Operation) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		if err := m.Desired("task", 1, 1, &f.spec, 4); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := m.Step(context.Background(), "task"); err == nil || f.starts != 0 {
				t.Fatal("a failed create went on", f.starts, err)
			}
		}
		creates := 3
		if lost {
			creates = 2
		}
		if err := m.Step(context.Background(), "task"); err != nil || f.starts != 1 || f.creates != creates {
			t.Fatal("the Task did not run after its create failed", f.creates, f.starts, err)
		}
	}

	f := makeStartFixture(t)
	f.onCreate = func() (int, error) { return http.StatusCreated, nil }
	f.onStart = func() error { f.gone = true; return errors.New("lost") }
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := m.Step(context.Background(), "task"); err == nil || f.starts != 1 || f.creates != 0 {
			t.Fatal("a Task whose Start was sent was made again", f.creates, f.starts, err)
		}
	}
}

// A witnessed Start the Engine refused before the container ran (it kept the
// error and exit code 128, no start time) is sent again under the same
// witness, instead of the Task waiting forever (lab 2026-12-07, b5a/a2: the
// Start failed while the bridge had lost its address pool).
func TestStartRefusedBeforeAnyRunIsSentAgain(t *testing.T) {
	f := makeStartFixture(t)
	f.onStart = func() error {
		if f.starts == 1 {
			f.native.State = &container.State{Status: container.StateCreated, Error: "failed to allocate pool", ExitCode: 128}
			f.startStatus = http.StatusInternalServerError
			return nil
		}
		f.startStatus = 0
		f.native.State = &container.State{Status: container.StateRunning, Running: true, Pid: 42, StartedAt: "2026-12-07T14:00:00Z"}
		return nil
	}
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err == nil || f.starts != 1 {
		t.Fatal("the refused Start was accepted", f.starts, err)
	}
	_ = m.Step(context.Background(), "task")
	if f.starts != 2 {
		t.Fatal("the refused Start was not sent again", f.starts)
	}
	// A lost reply on a container still shown as Created is sent again only
	// after the interval (TestStartRefusedByTheEngineIsSentAgainWithGrowingGaps).
	g := makeStartFixture(t)
	g.onStart = func() error { return io.ErrUnexpectedEOF }
	n, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), g.engine, g.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	if err = n.Desired("task", 1, 1, &g.spec, 4); err != nil {
		t.Fatal(err)
	}
	_ = n.Step(context.Background(), "task")
	if err = n.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || g.starts != 1 {
		t.Fatal("a Start with a lost reply was sent again at once", g.starts, err)
	}
}

func TestContainerStartFailed(t *testing.T) {
	for _, c := range []struct {
		state *container.State
		want  bool
	}{
		{&container.State{Status: container.StateCreated, Error: "failed to allocate pool", ExitCode: 128}, true},
		{&container.State{Status: container.StateCreated, Error: "x", StartedAt: "0001-01-01T00:00:00Z", FinishedAt: "0001-01-01T00:00:00Z"}, true},
		{&container.State{Status: container.StateCreated}, false},
		{&container.State{Status: container.StateCreated, Error: "x", StartedAt: "2026-12-07T14:00:00Z"}, false},
		{&container.State{Status: container.StateExited, Error: "x", ExitCode: 128}, false},
		{&container.State{Status: container.StateCreated, Error: "x", Pid: 7}, false},
		{nil, false},
	} {
		if got := engine.ContainerStartFailed(c.state); got != c.want {
			t.Fatalf("%+v: %v", c.state, got)
		}
	}
}

// The Engine answers the Start with an error and shows the witnessed container
// as Created, never started (no start time, no error, no exit code). That is
// the proof that no run happened, so the same Start goes again, after gaps that
// grow. A container that has run is never started again.
func TestStartRefusedByTheEngineIsSentAgainWithGrowingGaps(t *testing.T) {
	f := makeStartFixture(t)
	f.onStart = func() error {
		if f.starts < 3 {
			f.startStatus = http.StatusInternalServerError
			return nil
		}
		f.startStatus = 0
		f.native.State = &container.State{Status: container.StateRunning, Running: true, Pid: 42, StartedAt: "2026-12-24T10:00:00Z"}
		return nil
	}
	clock := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	oldNow, oldFirst := retireNow, retireFirstPass
	retireNow = func() time.Time { return clock }
	retireFirstPass = clock
	t.Cleanup(func() { retireNow, retireFirstPass = oldNow, oldFirst })
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), "task"); err == nil || f.starts != 1 {
		t.Fatal("the refused Start was accepted", f.starts, err)
	}
	// Inside the first interval nothing is sent.
	clock = clock.Add(startRetryFirst - time.Second)
	if err = m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.starts != 1 {
		t.Fatal("the Start went again inside the first interval", f.starts, err)
	}
	// After it, once; then the gap doubles.
	clock = clock.Add(2 * time.Second)
	if err = m.Step(context.Background(), "task"); err == nil || f.starts != 2 {
		t.Fatal("the refused Start was not sent again", f.starts, err)
	}
	clock = clock.Add(2*startRetryFirst - time.Second)
	if err = m.Step(context.Background(), "task"); !errors.Is(err, reconcile.ErrPending) || f.starts != 2 {
		t.Fatal("the gap did not grow", f.starts, err)
	}
	clock = clock.Add(2 * time.Second)
	if err = m.Step(context.Background(), "task"); err != nil || f.starts != 3 {
		t.Fatal("the Task did not run once the Engine took the Start", f.starts, err)
	}
	if err = m.Step(context.Background(), "task"); err != nil || f.starts != 3 {
		t.Fatal("a running container was started again", f.starts, err)
	}
	if _, ok := startTries.Load(f.native.ID); ok {
		t.Fatal("the record of a confirmed Start was kept")
	}
}

// A container that shows any trace of a run is never started again: it goes to
// the settlement of an exit, so a task meant to run once does not run twice.
func TestStartIsNotSentAgainOnceTheContainerHasRun(t *testing.T) {
	f := makeStartFixture(t)
	f.onStart = func() error {
		f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-12-24T10:00:00Z", FinishedAt: "2026-12-24T10:00:01Z"}
		f.startStatus = http.StatusInternalServerError
		return nil
	}
	clock := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	oldNow, oldFirst := retireNow, retireFirstPass
	retireNow = func() time.Time { return clock }
	retireFirstPass = clock
	t.Cleanup(func() { retireNow, retireFirstPass = oldNow, oldFirst })
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = m.Desired("task", 1, 1, &f.spec, 4); err != nil {
		t.Fatal(err)
	}
	_ = m.Step(context.Background(), "task")
	clock = clock.Add(time.Hour)
	_ = m.Step(context.Background(), "task")
	if f.starts != 1 {
		t.Fatal("a container that had run was started again", f.starts)
	}
}
