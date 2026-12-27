// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

// EngineContainer is a container as the archive and the rollback see it. Owned
// says it carries the sfc owner label; Created is the engine's creation time in
// Unix seconds. Identity is the engine ID, never the name: 0.2 can make a
// container with the name of an old one.
type EngineContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Owned   bool   `json:"owned"`
	Running bool   `json:"running"`
	Created int64  `json:"created"`
	// Key is the engine's org.sfc.key label: for an app's task container
	// "workload/task/<tenant>/<app>/<id>".
	Key string `json:"key,omitempty"`
}

// EngineVolume is an engine volume the same way; Key is "workload/volume/
// <tenant>/<app>/<id>" for an app's volume.
type EngineVolume struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owned bool   `json:"owned"`
	Key   string `json:"key,omitempty"`
}

// EngineNetwork is a network the same way.
type EngineNetwork struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Owned   bool   `json:"owned"`
	Created int64  `json:"created"`
}

// EngineState is the engine's containers and networks. The archive keeps it in
// the manifest (so it is covered by the archive's checks); the rollback
// compares the engine with it.
type EngineState struct {
	Containers []EngineContainer `json:"containers"`
	Networks   []EngineNetwork   `json:"networks"`
	Volumes    []EngineVolume    `json:"volumes,omitempty"`
}

// UsedPath is a running container and the host paths below the data directory
// that it uses.
type UsedPath struct {
	Name  string
	Paths []string
}

// enginePlan is what the rollback does to the engine.
type enginePlan struct {
	removeContainers []EngineContainer
	removeNetworks   []EngineNetwork
	notes            []string
}

// planEngine compares the live engine with the archived one by ID. It removes
// only what is owned by sfc, is not in the snapshot and was created after the
// archive was taken (0.2 made it). An owned thing that is not in the snapshot
// but is older is unknown: it is named and left. A container that is in the
// snapshot and is gone, or that ran then and has ended, is named and not
// started: the rollback cannot tell a service from a job that finished, and
// sfcd does not restart a container that ended, so the app is deployed again.
func planEngine(snap, live EngineState, taken int64) enginePlan {
	var p enginePlan
	inC := map[string]EngineContainer{}
	for _, c := range snap.Containers {
		inC[c.ID] = c
	}
	inN := map[string]bool{}
	for _, n := range snap.Networks {
		inN[n.ID] = true
	}
	liveC := map[string]EngineContainer{}
	for _, c := range live.Containers {
		liveC[c.ID] = c
		if _, ok := inC[c.ID]; ok || !c.Owned {
			continue
		}
		if c.Created >= taken {
			p.removeContainers = append(p.removeContainers, c)
		} else {
			p.notes = append(p.notes, fmt.Sprintf("container %s (%s) is owned by sfc, is not in the archive and is older than it: left alone", c.Name, c.ID))
		}
	}
	for _, n := range live.Networks {
		if inN[n.ID] || !n.Owned {
			continue
		}
		if n.Created >= taken {
			p.removeNetworks = append(p.removeNetworks, n)
		} else {
			p.notes = append(p.notes, fmt.Sprintf("network %s (%s) is owned by sfc, is not in the archive and is older than it: left alone", n.Name, n.ID))
		}
	}
	for _, c := range snap.Containers {
		now, ok := liveC[c.ID]
		switch {
		case !ok:
			p.notes = append(p.notes, fmt.Sprintf("old container %s is gone: its app is deployed again after the rollback", c.Name))
		case c.Running && !now.Running:
			p.notes = append(p.notes, fmt.Sprintf("old container %s ran when the archive was taken and has ended: not started (the rollback cannot tell a service from a finished job; sfcd does not start it: deploy the app again)", c.Name))
		}
	}
	sort.Strings(p.notes)
	return p
}

// classify splits the running containers that use paths below the data
// directory into those that block the rollback and those that do not. A
// container whose only paths below data are secret inputs (a running container
// keeps its own mount, so unmounting the tmpfs and renaming data do not hurt
// it) does not block; one that uses the secret socket directory loses its
// socket and is named. Anything else (the data of a cluster app, a volume) blocks.
func classify(dataDir string, used []UsedPath, out io.Writer) (blocking []string) {
	inputs := filepath.Join(dataDir, InputsMemoryDir)
	sockets := filepath.Join(inputs, "sfev")
	for _, u := range used {
		other, socket := false, false
		for _, p := range u.Paths {
			switch {
			case p == sockets || strings.HasPrefix(p, sockets+"/"):
				socket = true
			case p == inputs || strings.HasPrefix(p, inputs+"/"):
			default:
				other = true
			}
		}
		switch {
		case other:
			blocking = append(blocking, u.Name)
		case socket:
			fmt.Fprintf(out, "container %s loses its secret socket when the tmpfs is unmounted: restart it after sfcd is up\n", u.Name)
		}
	}
	sort.Strings(blocking)
	return blocking
}

// RedeployApp is an app that ran on this node when the archive was taken and
// has no running container now: the operator deploys it again.
type RedeployApp struct {
	Tenant, App string
	// Volumes says the app has an engine volume on this node, so it holds data
	// and is deployed first.
	Volumes    bool
	Containers []string
}

func (a RedeployApp) String() string { return a.Tenant + "/" + a.App }

// appOf reads tenant and app out of an engine key of the given kind prefix.
func appOf(key, prefix string) (tenant, app string, ok bool) {
	rest, found := strings.CutPrefix(key, prefix)
	if !found {
		return "", "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// redeployList lists the apps whose containers ran at archive time and do not
// run now (by container ID, so a 0.2 container with an old name does not
// count). Apps with a volume come first; each group is sorted by name.
func redeployList(snap, live EngineState) []RedeployApp {
	running := map[string]bool{}
	for _, c := range live.Containers {
		if c.Running {
			running[c.ID] = true
		}
	}
	vols := map[string]bool{}
	for _, v := range snap.Volumes {
		if t, a, ok := appOf(v.Key, "workload/volume/"); ok {
			vols[t+"/"+a] = true
		}
	}
	byApp := map[string]*RedeployApp{}
	for _, c := range snap.Containers {
		t, a, ok := appOf(c.Key, "workload/task/")
		if !c.Running || running[c.ID] || !ok {
			continue
		}
		k := t + "/" + a
		if byApp[k] == nil {
			byApp[k] = &RedeployApp{Tenant: t, App: a, Volumes: vols[k]}
		}
		byApp[k].Containers = append(byApp[k].Containers, c.Name)
	}
	out := make([]RedeployApp, 0, len(byApp))
	for _, a := range byApp {
		sort.Strings(a.Containers)
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Volumes != out[j].Volumes {
			return out[i].Volumes
		}
		return out[i].String() < out[j].String()
	})
	return out
}

// printRedeploy writes the list the rollback ends with.
func printRedeploy(out io.Writer, apps []RedeployApp) {
	if len(apps) == 0 {
		fmt.Fprintln(out, "redeploy: every app container of the archive runs again")
		return
	}
	fmt.Fprintf(out, "redeploy: %d app(s) ran on this node and do not run now; deploy them again, apps with a volume first:\n", len(apps))
	for _, a := range apps {
		note := ""
		if a.Volumes {
			note = " (has a volume)"
		}
		fmt.Fprintf(out, "  %s%s: %s\n", a, note, strings.Join(a.Containers, ", "))
	}
}
