// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

// A paused server (membership.Pause) stops its containers one at a time:
// those without a volume or fixed address first, and in each of the two groups
// a container before what it depends_on. Nothing is moved. Each
// is marked in the server's own database before the stop is sent. The pause
// is over after a new boot, at resume-node, or nodePauseIdle after the last
// stop unless it is held; the marked containers that were stopped then start
// by the path of the containers the engine stopped (engine_stopped.go), and
// are judged from there by start_tries.go.
const (
	nodePauseKey  = "engine-events/node-pause"
	nodePauseIdle = 30 * time.Minute
	// maxPauseRows is the limit of the list the stopped containers are started
	// from again.
	maxPauseRows = maxEngineStopped
)

const (
	pausePending uint8 = iota
	// pauseStopping is written before the stop is sent.
	pauseStopping
	pauseStopped
	// pauseLeft was not stopped; Why says why.
	pauseLeft
)

type pauseRow struct {
	Native string
	// Volume is a container with a volume or a fixed address: stopped last.
	Volume bool `json:",omitempty"`
	// Rank is the longest chain of this server's containers of the same app
	// that depend_on this one: the lower rank stops first.
	Rank  int    `json:",omitempty"`
	State uint8  `json:",omitempty"`
	Why   string `json:",omitempty"`
	// Task is the container's task key; Off is when its backends were taken
	// off the gateways (unix seconds, 0: not yet).
	Task string `json:",omitempty"`
	Off  int64  `json:",omitempty"`
}

type pauseRecord struct {
	Schema   int
	Revision uint64
	// Boot is the server's boot the pause began in (hex).
	Boot string
	// Done is when the last stop ended (unix seconds).
	Done int64 `json:",omitempty"`
	// Lifted: the marked containers were handed to their start.
	Lifted bool       `json:",omitempty"`
	Rows   []pauseRow `json:",omitempty"`
}

type pauseStep uint8

const (
	pauseIdle pauseStep = iota
	// pauseBegin makes the record of this pause.
	pauseBegin
	pauseStop
	// pauseFinish records that nothing is left to stop.
	pauseFinish
	// pauseLift starts what was stopped, and lifts the mark when it is set.
	pauseLift
)

// judgePause says what a server does next: mark is its mark in the member
// directory, rec its own record (nil: none) and boot its current boot.
// until is when to look again (unix seconds).
func judgePause(mark membership.Pause, rec *pauseRecord, boot string, now int64) (step pauseStep, until int64) {
	current := rec != nil && (mark.Revision == rec.Revision || !mark.Enabled)
	if rec != nil && !rec.Lifted && rec.Boot != boot {
		return pauseLift, 0
	}
	if !mark.Enabled {
		if rec != nil && !rec.Lifted {
			return pauseLift, 0
		}
		return pauseIdle, 0
	}
	if !current {
		return pauseBegin, 0
	}
	if rec.Lifted {
		// The containers were started; only the mark is still set.
		return pauseLift, 0
	}
	if slices.ContainsFunc(rec.Rows, func(r pauseRow) bool { return r.State == pausePending || r.State == pauseStopping }) {
		return pauseStop, 0
	}
	if rec.Done == 0 {
		return pauseFinish, 0
	}
	if mark.Hold {
		return pauseIdle, 0
	}
	if end := rec.Done + int64(nodePauseIdle/time.Second); now < end {
		return pauseIdle, end
	}
	return pauseLift, 0
}

// nextPauseRow is the row to stop next: containers without a volume or fixed
// address first, then by rank.
func nextPauseRow(rows []pauseRow) int {
	next := -1
	for i, r := range rows {
		if r.State != pausePending && r.State != pauseStopping {
			continue
		}
		if next < 0 || !r.Volume && rows[next].Volume || r.Volume == rows[next].Volume && r.Rank < rows[next].Rank {
			next = i
		}
	}
	return next
}

// rankPauseRows gives each row its place in the depends_on order of its app.
func rankPauseRows(apps control.Apps, rows []pauseRow) {
	type member struct{ app, service string }
	needs := map[member][]string{}
	fixed := map[string]bool{}
	of := map[string]member{}
	for _, app := range apps.Records() {
		inventory, ok := apps.Inventory(app.Tenant, app.App)
		if !ok {
			continue
		}
		for _, claim := range inventory.ReadClaims() {
			var service deployment.ComposeService
			if claim.Removed || claim.Step.Kind != "task" || json.Unmarshal(claim.Step.Goal, &service) != nil {
				continue
			}
			parts := strings.Split(claim.Step.Key, "/")
			if len(parts) < 5 {
				continue
			}
			m := member{app.Tenant + "/" + app.App, parts[4]}
			of[claim.Step.Key] = m
			needs[m] = slices.Collect(maps.Keys(service.DependsOn))
			for _, network := range service.Networks {
				if network.IPv4 != "" || network.IPv6 != "" {
					fixed[claim.Step.Key] = true
				}
			}
		}
	}
	local := map[member]bool{}
	for _, row := range rows {
		if m, ok := of[row.Task]; ok {
			local[m] = true
		}
	}
	// A compose file has no cycle, so one round per service is enough.
	rank := map[member]int{}
	for range len(local) {
		for m := range local {
			for _, dep := range needs[m] {
				d := member{m.app, dep}
				if local[d] {
					rank[d] = max(rank[d], rank[m]+1)
				}
			}
		}
	}
	for i := range rows {
		rows[i].Rank = rank[of[rows[i].Task]]
		rows[i].Volume = rows[i].Volume || fixed[rows[i].Task]
	}
}

func (r *Runtime) loadPause() (*pauseRecord, error) {
	raw, err := r.reports.GetBounded(nodePauseKey, 512*maxPauseRows)
	if errors.Is(err, storage.ErrMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := schema.Decode[pauseRecord](raw)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (r *Runtime) savePause(rec pauseRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := r.reports.Write(map[string][]byte{nodePauseKey: raw}); err != nil {
		return err
	}
	r.keepPaused(rec)
	return nil
}

// keepPaused is the set pausedNative reads.
func (r *Runtime) keepPaused(rec pauseRecord) {
	set, off := map[string]bool{}, map[string]bool{}
	for _, row := range rec.Rows {
		if !rec.Lifted && row.Off != 0 && row.State != pauseLeft {
			off[row.Task] = true
		}
		if !rec.Lifted && (row.State == pauseStopping || row.State == pauseStopped) {
			set[row.Native] = true
		}
	}
	r.pausedNatives.Store(&set)
	r.pausedTasks.Store(&off)
}

// pauseHeld answers whether a pause keeps the app's wave from stopping what
// this server runs for it.
func (r *Runtime) pauseHeld(s state.State) func(tenant, app string) bool {
	d, err := r.controlPolicy.Members(s)
	if err != nil {
		return func(string, string) bool { return false }
	}
	paused := func(node string) bool { return d.Pause(node).Enabled }
	var apps *control.Apps
	node := r.installation.record.Root.Self.ID
	return func(tenant, app string) bool {
		if apps == nil {
			read, err := r.controlPolicy.ReadApps(s)
			if err != nil {
				return false
			}
			apps = &read
		}
		inventory, ok := apps.Inventory(tenant, app)
		if !ok {
			return false
		}
		if retirement, open := inventory.Retirement(); !open || !retirement.KeepExecution || retirement.Down {
			return false
		}
		// On the paused server itself its own drain takes the backends off.
		return !paused(node) && inventory.HeldRetirementNode(node, paused) != ""
	}
}

// pausedTask reports whether the pause took task's backends off the gateways.
func (r *Runtime) pausedTask(task string) bool {
	set := r.pausedTasks.Load()
	return set != nil && (*set)[task]
}

// pausedNative reports whether the pause stopped container native and it has
// not been handed back to its start: its end is no failure, and no restart
// policy starts it.
func (r *Runtime) pausedNative(native string) bool {
	set := r.pausedNatives.Load()
	return set != nil && (*set)[native]
}

// stepRunning is a task step of a server that was sent and has not been
// reported yet, or "".
func stepRunning(apps control.Apps, owner [32]byte) string {
	for _, app := range apps.Records() {
		e, ok := apps.Execution(app.Tenant, app.App)
		if status := e.Status(); !ok || status != "Applying" {
			continue
		}
		for _, step := range e.Steps() {
			if step.Kind != "task" || step.Owner != owner {
				continue
			}
			if stage, ok := e.Stage(step.Key); ok && stage.Command != nil && !stage.Sendable() && stage.Observation == nil {
				return step.Key
			}
		}
	}
	return ""
}

// advanceNodePause makes one step of this server's pause. A stop waits as
// long as the container's grace, so it runs beside the pass, one at a time,
// and is the only writer of the record meanwhile.
func (r *Runtime) advanceNodePause(ctx context.Context, v cluster.View, apps control.Apps) error {
	if r.reports == nil || r.docker == nil || r.pauseStopBusy.Load() {
		return nil
	}
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return err
	}
	node := r.installation.record.Root.Self.ID
	rec, err := r.loadPause()
	if err != nil {
		return err
	}
	if rec != nil {
		r.keepPaused(*rec)
	}
	mark := d.Pause(node)
	if rec == nil && !mark.Enabled {
		return nil
	}
	boot, err := r.pauseBoot()
	if err != nil {
		return err
	}
	step, until := judgePause(mark, rec, boot, time.Now().Unix())
	switch step {
	case pauseIdle:
		if until > 0 {
			r.wakeAt(uint64(until))
		}
	case pauseBegin:
		// A step already sent goes to its end before anything stops.
		if key := stepRunning(apps, r.Identity.Public); key != "" && time.Since(time.Unix(mark.At, 0)) < pauseBound {
			logsub.Changed(logsub.Engine, "node-pause-begin", "node pause: waiting for the running deploy step %s", key)
			r.wakeAt(uint64(time.Now().Unix()) + 2)
			return nil
		}
		rows, err := r.pauseRows(ctx, apps)
		if err != nil {
			return err
		}
		if rec != nil && !rec.Lifted {
			// Resumed and paused again before this server saw the resume.
			rows = carryPaused(rec.Rows, rows)
		}
		rows = boundPauseRows(rows)
		rankPauseRows(apps, rows)
		if err := r.suspendCopies(ctx, v, rows); err != nil {
			return err
		}
		// The next leader is another server before this one's containers go.
		if handed, err := r.Engine().HandOffLeadership(ctx); err != nil {
			logsub.Warnf(logsub.Engine, "node pause: leadership was not handed over: %v", err)
		} else if handed {
			logsub.Infof(logsub.Engine, "node pause: leadership handed over")
		}
		logsub.Infof(logsub.Engine, "node pause: %d containers to stop", len(rows))
		if err := r.savePause(pauseRecord{Schema: 1, Revision: mark.Revision, Boot: boot, Rows: rows}); err != nil {
			return err
		}
		r.wakeModules()
	case pauseStop:
		i := nextPauseRow(rec.Rows)
		r.pauseStopBusy.Store(true)
		go func(rec pauseRecord) {
			stop, err := r.drainPauseRow(r.ctx, &rec, i)
			if stop && err == nil {
				err = r.stopPauseRow(r.ctx, &rec, i)
			}
			r.pauseStopBusy.Store(false)
			if r.ctx.Err() != nil {
				return
			}
			if err != nil {
				logsub.Changed(logsub.Engine, "node-pause-stop", "node pause: %v", err)
				return
			}
			r.wakeModules()
		}(*rec)
	case pauseFinish:
		rec.Done = time.Now().Unix()
		logsub.Infof(logsub.Engine, "node pause: nothing left to stop; the server may be rebooted")
		if err := r.savePause(*rec); err != nil {
			return err
		}
		// Someone may be waiting to reboot: report it now.
		if r.obsTopics != nil {
			r.obsTopics.measureNow()
		}
		r.wakeModules()
	case pauseLift:
		if !rec.Lifted {
			for _, row := range rec.Rows {
				if row.State == pauseStopping || row.State == pauseStopped {
					r.markEngineStopped(row.Native)
				}
			}
			rec.Lifted = true
			if err := r.savePause(*rec); err != nil {
				return err
			}
			logsub.Infof(logsub.Engine, "node pause: over; the stopped containers start again")
			r.wakeModules()
		}
		if mark.Enabled && mark.Revision == rec.Revision {
			return r.memberReport(ctx, v, control.MemberReport{Action: control.PauseLiftAction, Node: node, Expected: d.Revision})
		}
	}
	return nil
}

// SimulateBoots makes the pause take the server's boot from the file at path
// while it exists. For tests, which cannot reboot the machine; no
// configuration sets it.
func (r *Runtime) SimulateBoots(path string) { r.simulatedBoot.Store(&path) }

func (r *Runtime) pauseBoot() (string, error) {
	if path := r.simulatedBoot.Load(); path != nil {
		if raw, err := os.ReadFile(*path); err == nil {
			return string(raw), nil
		}
	}
	id, err := services.NativeBootID()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

// pauseRows lists this server's running containers of apps and standalone
// containers. A container that ended before, or that a user stopped, is not
// listed and is not started afterwards.
func (r *Runtime) pauseRows(ctx context.Context, apps control.Apps) ([]pauseRow, error) {
	kept := r.Engine().ClusterFeatures().Has(buildinfo.AppKeptTaskStartV1)
	var natives []string
	tasks := map[string]string{}
	for _, w := range apps.AppTaskWork(r.Identity.Public, kept) {
		natives = append(natives, w.Target.NativeID)
		tasks[w.Target.NativeID] = w.Target.Instance
	}
	for _, w := range apps.StandaloneWork(r.Identity.Public, r.Engine().ClusterFeatures().Has(buildinfo.AppStandaloneAgainV1)) {
		if w.Target != nil && w.Metadata.Desired == "running" {
			natives = append(natives, w.Target.NativeID)
		}
	}
	slices.Sort(natives)
	var rows []pauseRow
	for _, native := range slices.Compact(natives) {
		got, err := r.docker.ContainerInspect(ctx, native)
		if err != nil {
			logsub.Warnf(logsub.Engine, "node pause: container %s: %v", native, err)
			continue
		}
		if got.Container.State == nil || !got.Container.State.Running {
			continue
		}
		rows = append(rows, pauseRow{Native: native, Task: tasks[native], Volume: slices.ContainsFunc(got.Container.Mounts, func(m container.MountPoint) bool { return m.Type == mount.TypeVolume || m.Type == mount.TypeBind })})
	}
	return rows, nil
}

// boundPauseRows keeps the last maxPauseRows rows: the ones carried over from
// an earlier pause are last, and are stopped already.
func boundPauseRows(rows []pauseRow) []pauseRow {
	over := len(rows) - maxPauseRows
	if over <= 0 {
		return rows
	}
	logsub.Warnf(logsub.Engine, "node pause: %d containers are over the limit of %d and keep running", over, maxPauseRows)
	return rows[over:]
}

// suspendCopies marks the rows whose service has a healthy copy on another
// server:
// their backends leave the gateways at once, so the waits run side by side.
func (r *Runtime) suspendCopies(ctx context.Context, v cluster.View, rows []pauseRow) error {
	p, err := r.controlPolicy.BorrowedProjection(v.State)
	if err != nil {
		return err
	}
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return err
	}
	var tasks []string
	for _, row := range rows {
		if row.Off == 0 {
			tasks = append(tasks, row.Task)
		}
	}
	copies, now := r.healthyCopies(ctx, p, func(n string) bool { return n != "" && d.Pause(n).Enabled }, tasks), time.Now().Unix()
	for i := range rows {
		if rows[i].Off == 0 && copies[rows[i].Task] {
			rows[i].Off = now
		}
	}
	return nil
}

// carryPaused adds to rows the containers an earlier pause that was not
// lifted had stopped or was stopping: they are not running any more, so the
// new list alone would never start them again.
func carryPaused(old, rows []pauseRow) []pauseRow {
	for _, row := range old {
		if row.State != pauseStopping && row.State != pauseStopped {
			continue
		}
		if slices.ContainsFunc(rows, func(r pauseRow) bool { return r.Native == row.Native }) {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// pauseStopOutcome is the row after its stop request. A request cut short by
// sfcd, or whose reply was lost, may still stop the container: the row stays
// marked unless the container is known to run. interrupted is sfcd ending.
func pauseStopOutcome(interrupted bool, stop error, running func() (bool, error)) (state uint8, why string) {
	switch {
	case stop == nil:
		return pauseStopped, ""
	case interrupted:
		return pauseStopping, ""
	}
	if up, err := running(); err != nil || !up {
		return pauseStopped, ""
	}
	return pauseLeft, stop.Error()
}

// stopPauseRow marks row i and then stops its container by its own stop
// signal and grace.
func (r *Runtime) stopPauseRow(ctx context.Context, rec *pauseRecord, i int) error {
	row := &rec.Rows[i]
	row.State = pauseStopping
	if err := r.savePause(*rec); err != nil {
		return err
	}
	got, err := r.docker.ContainerInspect(ctx, row.Native)
	if err == nil {
		err = r.docker.StopContainer(ctx, row.Native, createdStopPolicy(got.Container.Config))
	}
	row.State, row.Why = pauseStopOutcome(ctx.Err() != nil, err, func() (bool, error) {
		now, err := r.docker.ContainerInspect(ctx, row.Native)
		if err != nil || now.Container.State == nil {
			return false, errors.Join(errors.New("container state is not known"), err)
		}
		return now.Container.State.Running, nil
	})
	if row.State == pauseStopping {
		return nil
	}
	if row.State == pauseLeft {
		logsub.Warnf(logsub.Engine, "node pause: container %s is left running: %v", row.Native, err)
	}
	return r.savePause(*rec)
}

// createdStopPolicy is the stop signal and grace a container was created with.
func createdStopPolicy(cfg *container.Config) engine.StopPolicy {
	p := engine.StopPolicy{GraceSeconds: engine.DefaultStopGrace, Signal: "SIGTERM"}
	if cfg != nil {
		if signal, err := engine.NormalizeStopSignal(cfg.StopSignal); err == nil && signal != "" {
			p.Signal = signal
		}
		if cfg.StopTimeout != nil {
			p.GraceSeconds = *cfg.StopTimeout
		}
	}
	return p
}
