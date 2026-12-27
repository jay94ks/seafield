// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"github.com/jay94ks/seafield/internal/nodeengine"
	"net/http"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// engineSettingsView is node.yaml's engine values, or those the engine
// started with.
type engineSettingsView struct {
	Build   bool   `json:"build"`
	Quiet   string `json:"quiet"`
	Wait    string `json:"wait"`
	LogSize uint64 `json:"logSize"`
}

// engineContainerView is one running container; a pressure of -1 is one the
// node's kernel does not report.
type engineContainerView struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	OOMKills uint64         `json:"oomKills"`
	LastOOM  int64          `json:"lastOom,omitempty"`
	CPU      float64        `json:"cpu"`
	Memory   float64        `json:"memory"`
	IO       float64        `json:"io"`
	Log      *engineLogView `json:"log,omitempty"`
}

type engineLogView struct {
	Busy    bool   `json:"busy,omitempty"`
	Bytes   int64  `json:"bytes"`
	Limit   int64  `json:"limit"`
	First   uint64 `json:"first"`
	Last    uint64 `json:"last"`
	Acked   uint64 `json:"acked"`
	Dropped uint64 `json:"dropped"`
}

type engineView struct {
	Name           string                `json:"name"`
	Version        string                `json:"version"`
	API            string                `json:"api"`
	Boot           string                `json:"boot,omitempty"`
	Event          uint64                `json:"event"`
	Behind         uint64                `json:"behind"`
	Gaps           uint64                `json:"gaps"`
	Settings       engineSettingsView    `json:"settings"`
	Applied        engineSettingsView    `json:"applied"`
	RestartNeeded  bool                  `json:"restartNeeded,omitempty"`
	FileUnread     bool                  `json:"fileUnread,omitempty"`
	RestartUnknown string                `json:"restartUnknown,omitempty"`
	Containers     []engineContainerView `json:"containers"`
	Truncated      bool                  `json:"truncated,omitempty"`
	Images         int                   `json:"images"`
	Volumes        int                   `json:"volumes"`
	Networks       int                   `json:"networks"`
	Disk           *engineDiskView       `json:"disk,omitempty"`
	DiskFailed     bool                  `json:"diskFailed,omitempty"`
	FileDigest     string                `json:"fileDigest,omitempty"`
	LogSince       int64                 `json:"logSince,omitempty"`
	LogsUnknown    bool                  `json:"logsUnknown,omitempty"`
	LogsFailed     bool                  `json:"logsFailed,omitempty"`
}

// GET /nodes/{node}/engine?disk=1 → node-engine. System administrators only;
// read on demand, nothing cached. A server that cannot answer (an older
// build, unreachable, no engine) is 503 `unavailable`.
func (s *Server) handleNodeEngine(w http.ResponseWriter, r *http.Request, ws *webSession) {
	disk := r.URL.Query().Get("disk") == "1"
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (engineView, error) {
		e, err := c.NodeEngine(ctx, r.PathValue("node"), disk)
		if err != nil {
			return engineView{}, err
		}
		out := engineView{Name: e.Name, Version: e.Version, API: e.API, Boot: e.Boot, Event: e.Event, Behind: e.Behind, Gaps: e.Gaps,
			Settings: engineSettingsView(e.Settings), Applied: engineSettingsView(e.Applied), RestartNeeded: e.RestartNeeded, FileUnread: e.FileUnread, RestartUnknown: e.RestartUnknown, Disk: engineDisk(e.Disk), DiskFailed: e.DiskFailed, FileDigest: e.FileDigest,
			Containers: make([]engineContainerView, 0, len(e.Containers)), Truncated: e.Truncated,
			Images: e.Images, Volumes: e.Volumes, Networks: e.Networks,
			LogSince: e.LogSince, LogsUnknown: e.LogsUnknown, LogsFailed: e.LogsFailed}
		for _, ct := range e.Containers {
			view := engineContainerView{ID: ct.ID, Name: ct.Name, OOMKills: ct.OOMKills, LastOOM: ct.LastOOM, CPU: ct.CPU, Memory: ct.Memory, IO: ct.IO}
			if ct.Log != nil {
				log := engineLogView(*ct.Log)
				view.Log = &log
			}
			out.Containers = append(out.Containers, view)
		}
		return out, nil
	})
}

type engineChangeView struct {
	Code       string `json:"code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Builds     int    `json:"builds"`
	Sessions   int    `json:"sessions"`
	Restarting bool   `json:"restarting,omitempty"`
}

// POST /nodes/{node}/engine {action, digest?, build?, quiet?, wait?, size?}
// → node-engine-change. System administrators only; the node checks them
// again. action: save (digest is fileDigest of the read the values came
// from), plan, restart or status.
func (s *Server) handleNodeEngineChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Action string  `json:"action"`
		Digest string  `json:"digest,omitempty"`
		Build  *bool   `json:"build,omitempty"`
		Quiet  *string `json:"quiet,omitempty"`
		Wait   *string `json:"wait,omitempty"`
		Size   *string `json:"size,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	change := nodeengine.Change{Node: r.PathValue("node"), Action: req.Action, Digest: req.Digest, Build: req.Build, Quiet: req.Quiet, Wait: req.Wait, Size: req.Size}
	if change.Action == nodeengine.ActionRestart {
		change.Time = time.Now().UnixMilli()
	}
	if !change.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "action save needs digest and at least one value; plan, restart and status take none")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (engineChangeView, error) {
		res, err := c.NodeEngineChange(ctx, change)
		if err != nil {
			return engineChangeView{}, err
		}
		return engineChangeView{Code: res.Code, Reason: res.Reason, Builds: res.Builds, Sessions: res.Sessions, Restarting: res.Restarting}, nil
	})
}

type engineDiskView struct {
	Images     uint64 `json:"images"`
	Containers uint64 `json:"containers"`
	Volumes    uint64 `json:"volumes"`
	BuildCache uint64 `json:"buildCache"`
}

func engineDisk(d *nodeengine.DiskUse) *engineDiskView {
	if d == nil {
		return nil
	}
	return (*engineDiskView)(d)
}
