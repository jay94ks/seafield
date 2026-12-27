// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeengine"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

// nodeEngineWait bounds one read of the engine, nodeDiskWait its account of
// what it stores on top of it.
const (
	nodeEngineWait = 4 * time.Second
	nodeDiskWait   = 20 * time.Second
	nodeLogsWait   = 3 * time.Second
)

// maxOOMTimes bounds the containers whose last OOM is remembered.
const maxOOMTimes = 1024

// oomTimes is when each container last reported an OOM, since sfcd started.
type oomTimes struct {
	mu sync.Mutex
	at map[string]int64
}

func (o *oomTimes) note(id string, at int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.at == nil || len(o.at) >= maxOOMTimes {
		o.at = map[string]int64{}
	}
	o.at[id] = at
}

func (o *oomTimes) last(id string) int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.at[id]
}

func (r *Runtime) oomEvents() engine.EventsHandler {
	return engine.EventsHandler{
		Name: "oom-times",
		Handle: func(_ context.Context, e engine.EventsRecord) error {
			if e.Event.Type == events.ContainerEventType && e.Event.Action == events.ActionOOM {
				r.ooms.note(e.Event.Actor.ID, e.Event.Time)
			}
			return nil
		},
		Rescan: func(context.Context) error { return nil },
	}
}

// serveNodeEngine answers SFCP NodeEngine for members: this node's engine as
// read now. The administrator check was made by the node the user spoke to.
func (r *Runtime) serveNodeEngine() error {
	return r.Mesh.OnNodeEngine(func(ctx context.Context, _ *sfcp.Session, body []byte) ([]byte, error) {
		req, err := schema.Decode[nodeengine.Request](body)
		if err != nil || !req.Valid() {
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(r.readNodeEngine(ctx, req))
	})
}

// readNodeEngine reads this node's engine. An engine that does not answer is
// a code; the reason is logged here.
func (r *Runtime) readNodeEngine(ctx context.Context, req nodeengine.Request) nodeengine.Reply {
	read, cancel := context.WithTimeout(ctx, nodeEngineWait)
	defer cancel()
	report, err := r.nodeEngineReport(read)
	if err != nil {
		logsub.Changed(logsub.Engine, "node-engine-read", "reading the engine for its screen failed: %v", err)
		return nodeengine.Reply{Schema: 1, Code: nodeengine.CodeFailed}
	}
	logsub.ClearChanged(logsub.Engine, "node-engine-read")
	if req.Disk {
		report.Disk = r.engineDiskUse(ctx)
		report.DiskFailed = report.Disk == nil
	}
	return nodeengine.Reply{Schema: 1, Report: report}
}

func (r *Runtime) nodeEngineReport(ctx context.Context) (nodeengine.Report, error) {
	var out nodeengine.Report
	if r.docker == nil {
		return out, context.DeadlineExceeded
	}
	info, err := r.docker.Info(ctx)
	if err != nil {
		return out, err
	}
	ping, err := r.docker.Ping(ctx)
	if err != nil {
		return out, err
	}
	out.Name, out.Version, out.API = info.Info.Name, info.Info.ServerVersion, ping.APIVersion
	if c := r.engineEvents; c != nil {
		cursor, received := c.Cursor(), c.Received()
		out.Boot, out.Event, out.Gaps = cursor.Boot, received, c.Gaps()
		out.Behind = received - min(received, cursor.Last)
	}
	node, fileErr := wantedNode(r.nodeFilePath(), r.installation.config)
	if fileErr == nil && r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeEngineChangeV1) {
		out.FileDigest = fileDigest(r.nodeFilePath())
	}
	out.FileUnread = fileErr != nil
	out.Settings = engineSettings(node.Engine)
	applied, restart, daemonErr := appliedEngine(config.EngineDaemonPath, node.Engine, len(node.Containers.Root) > 0)
	out.Applied = applied
	switch {
	case fileErr != nil:
		out.RestartUnknown = short("node.yaml: " + fileErr.Error())
	case daemonErr != nil:
		out.RestartUnknown = short("daemon.json: " + daemonErr.Error())
	default:
		out.RestartNeeded = restart
	}
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return out, err
	}
	slices.SortFunc(list.Items, func(a, b container.Summary) int { return strings.Compare(a.ID, b.ID) })
	if len(list.Items) > nodeengine.MaxContainers {
		list.Items, out.Truncated = list.Items[:nodeengine.MaxContainers], true
	}
	out.Containers = []nodeengine.Container{}
	for _, item := range list.Items {
		c := nodeengine.Container{ID: item.ID, LastOOM: r.ooms.last(item.ID)}
		if len(item.Names) > 0 {
			c.Name = strings.TrimPrefix(item.Names[0], "/")
		}
		dir := ""
		if inspected, err := r.docker.API.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{}); err == nil && inspected.Container.State != nil && inspected.Container.State.Pid > 0 {
			dir = nodeengine.CgroupOf(nodeengine.Root, "/proc/"+strconv.Itoa(inspected.Container.State.Pid)+"/cgroup")
		}
		nodeengine.Counters(dir, &c)
		out.Containers = append(out.Containers, c)
	}
	images, err := r.docker.API.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return out, err
	}
	volumes, err := r.docker.API.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return out, err
	}
	networks, err := r.docker.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return out, err
	}
	out.Images, out.Volumes, out.Networks = len(images.Items), len(volumes.Items), len(networks.Items)
	// Last, and with its own limit: a stalled log session costs only its
	// numbers.
	r.addLogQueues(ctx, &out)
	return out, nil
}

// addLogQueues joins the engine's log queues to the report's containers. A
// failure leaves the report without them.
func (r *Runtime) addLogQueues(ctx context.Context, out *nodeengine.Report) {
	ctx, cancel := context.WithTimeout(ctx, nodeLogsWait)
	defer cancel()
	since, queues, err := engineLogs{r: r}.Stats(ctx)
	if errors.Is(err, errStatsUnknown) {
		out.LogsUnknown = true
		logsub.Changed(logsub.Engine, "node-engine-log-stats", "%v", err)
		return
	}
	if err != nil {
		out.LogsFailed = true
		logsub.Changed(logsub.Engine, "node-engine-log-stats", "reading the log queues failed: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Engine, "node-engine-log-stats")
	joinLogQueues(out, since, queues)
}

func joinLogQueues(out *nodeengine.Report, since time.Time, queues []engineLogStats) {
	out.LogSince = since.Unix()
	byID := make(map[string]engineLogStats, len(queues))
	for _, q := range queues {
		byID[q.Container] = q
	}
	for i := range out.Containers {
		if q, ok := byID[out.Containers[i].ID]; ok {
			out.Containers[i].Log = &nodeengine.LogQueue{Busy: q.Busy, Bytes: q.Bytes, Limit: q.Limit, First: q.First, Last: q.Last, Acked: q.Acked, Dropped: q.Dropped}
		}
	}
}

// engineSettings is node.yaml's engine section with defaults filled in.
func engineSettings(e config.Engine) nodeengine.Settings {
	quiet, _ := e.Logs.NotifyQuietDuration()
	wait, _ := e.Logs.NotifyMaxWaitDuration()
	size, _ := e.Logs.MaxSizeBytes()
	return nodeengine.Settings{Build: e.BuildEnabled(), Quiet: quiet.String(), Wait: wait.String(), LogSize: uint64(max(size, 0))}
}

// appliedEngine reads the daemon.json at path, which sfed.service writes from
// node.yaml at every start: restart says it is not what e would write now.
func appliedEngine(path string, e config.Engine, rootContainers bool) (nodeengine.Settings, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nodeengine.Settings{}, false, err
	}
	var d struct {
		LogOpts struct {
			Quiet string `json:"notify-quiet"`
			Wait  string `json:"notify-max-wait"`
			Size  string `json:"max-size"`
		} `json:"log-opts"`
		Features map[string]bool `json:"features"`
	}
	if err = json.Unmarshal(raw, &d); err != nil {
		return nodeengine.Settings{}, false, err
	}
	applied := nodeengine.Settings{Build: d.Features["buildkit"], Quiet: d.LogOpts.Quiet, Wait: d.LogOpts.Wait}
	if k, err := strconv.ParseUint(strings.TrimSuffix(d.LogOpts.Size, "k"), 10, 64); err == nil {
		applied.LogSize = k << 10
	}
	want, err := config.RenderEngineDaemon(e, rootContainers)
	if err != nil {
		return applied, false, err
	}
	return applied, string(want) != string(raw), nil
}

// wantedNode is node.yaml as it is now, which is what the engine would start
// with: sfcd keeps the file it started with. An error means the file does not
// pass the check `sfcd check` reads it with, and started is returned.
func wantedNode(path string, started config.Node) (config.Node, error) {
	if path == "" {
		return started, nil
	}
	node, err := config.LoadNode(path)
	if err != nil {
		logsub.Changed(logsub.Engine, "node-engine-file", "node.yaml cannot be read, the engine screen shows the settings sfcd started with: %v", err)
		return started, err
	}
	logsub.ClearChanged(logsub.Engine, "node-engine-file")
	return node, nil
}

// short keeps a reason to a length a screen can show.
func short(s string) string {
	if len(s) > 200 {
		return strings.ToValidUTF8(s[:200], "")
	}
	return s
}

// engineDiskUse asks the engine what it stores, nil if it does not answer in
// time.
func (r *Runtime) engineDiskUse(ctx context.Context) *nodeengine.DiskUse {
	if r.docker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, nodeDiskWait)
	defer cancel()
	du, err := r.docker.API.DiskUsage(ctx, client.DiskUsageOptions{Images: true, Containers: true, Volumes: true, BuildCache: true})
	if err != nil {
		logsub.Changed(logsub.Engine, "node-engine-disk", "the engine did not say what it stores: %v", err)
		return nil
	}
	logsub.ClearChanged(logsub.Engine, "node-engine-disk")
	size := func(n int64) uint64 { return uint64(max(n, 0)) }
	return &nodeengine.DiskUse{Images: size(du.Images.TotalSize), Containers: size(du.Containers.TotalSize), Volumes: size(du.Volumes.TotalSize), BuildCache: size(du.BuildCache.TotalSize)}
}

// SetNodeFile names the node.yaml this server was started with.
// It is set after the server already answers requests.
func (r *Runtime) SetNodeFile(path string) { r.nodeFile.Store(&path) }

func (r *Runtime) nodeFilePath() string {
	if p := r.nodeFile.Load(); p != nil {
		return *p
	}
	return ""
}

// nodeEngine reads the engine of node (owner is its current key): this node
// answers itself, another one is asked over SFCP, only when the cluster
// agreed on the feature.
func (r *Runtime) nodeEngine(ctx context.Context, node string, owner [32]byte, req nodeengine.Request) (nodeengine.Reply, error) {
	if owner == r.commandIdentity().Public || owner == r.Identity.Public {
		return r.readNodeEngine(ctx, req), nil
	}
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeEngineV1) {
		logsub.Changed(logsub.Engine, "node-engine-ask/"+node, "%s is not asked about its engine: not every node has node-engine yet", node)
		return nodeengine.Reply{}, sfcp.ErrAdmission
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member || peer.ID != node {
		logsub.Changed(logsub.Engine, "node-engine-ask/"+node, "%s is not asked about its engine: it is not a connected member under its current key", node)
		return nodeengine.Reply{}, sfcp.ErrAdmission
	}
	wait := nodeEngineWait + time.Second
	if req.Disk {
		wait += nodeDiskWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	key := "node-engine-ask/" + node
	fail := func(err error) (nodeengine.Reply, error) {
		logsub.Changed(logsub.Engine, key, "asking %s about its engine failed: %v", node, err)
		return nodeengine.Reply{}, err
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return fail(err)
	}
	raw, _ := json.Marshal(req)
	reply, err := session.CallNodeEngine(ctx, raw)
	if err != nil {
		return fail(err)
	}
	out, err := schema.DecodeLenient[nodeengine.Reply](reply)
	if err != nil || out.Schema != 1 {
		return fail(sfcp.ErrAdmission)
	}
	logsub.ClearChanged(logsub.Engine, key)
	return out, nil
}
