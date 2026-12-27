// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/observability"
)

const (
	waitNotStarted = " is ready; its server has not started it (see that server's log)"
	waitNotHealthy = ": the new container is not healthy yet"
	waitNotDone    = ": it has not finished"

	volumeUnavailable = "a volume of it cannot be opened: see that its disk is mounted (the server's log has the cause)"
)

// appWaitReasons puts into the waiting lines of a deploy what the servers
// report: why a server cannot start a step, that a new container exits after
// it starts, and where the images of a waiting wave stand (images; nil when no
// wave waits for them). Any other line without a fresh report stays as it is.
func appWaitReasons(waiting []string, reports []observability.Report, now uint64, tenant, app string, images *imageWaiting) []string {
	prefix := "workload/task/" + tenant + "/" + app + "/"
	for i, line := range waiting {
		if head, image, ok := strings.Cut(line, deployment.WaitingImage); ok {
			_, node, _ := waitingStep(head, "")
			if images != nil {
				if why := images.reason(reports, now, tenant, app, node); why != "" {
					waiting[i] = head + deployment.WaitingImage + image + " (" + why + ")"
				}
			}
			continue
		}
		if step, node, ok := waitingStep(line, waitNotStarted); ok {
			if why := startFailure(reports, now, tenant, app, strings.TrimPrefix(step, prefix), node); why != "" {
				waiting[i] = step + " on " + node + " cannot start: " + why
			} else if pull := stepPull(reports, now, step, node); pull != "" {
				waiting[i] = step + " on " + node + " is getting its image: " + pull
			}
			continue
		}
		for _, suffix := range []string{waitNotHealthy, waitNotDone} {
			head, node, ok := waitingStep(line, suffix)
			if !ok {
				continue
			}
			step := head[strings.LastIndexByte(head, ' ')+1:]
			if why := startFailure(reports, now, tenant, app, strings.TrimPrefix(step, prefix), node); why != "" {
				waiting[i] = head + " on " + node + ": it cannot start: " + why
			} else if why = exitsAfterStart(reports, now, step, node); why != "" {
				waiting[i] = head + " on " + node + ": the new container " + why
			}
		}
	}
	return waiting
}

// stepPull is how far node is with the image of the container it makes for
// step.
func stepPull(reports []observability.Report, now uint64, step, node string) string {
	for _, r := range reports {
		if r.Node != node || r.Host == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, p := range r.Host.Pulls {
			if p.Key == step {
				return pullLine(p.Progress, r.At)
			}
		}
	}
	return ""
}

// waitingStep splits "STEP on NODE" + suffix.
func waitingStep(line, suffix string) (step, node string, ok bool) {
	rest, ok := strings.CutSuffix(line, suffix)
	if !ok {
		return "", "", false
	}
	at := strings.LastIndex(rest, " on ")
	if at < 0 {
		return "", "", false
	}
	return rest[:at], rest[at+4:], true
}

func startFailure(reports []observability.Report, now uint64, tenant, app, task, node string) string {
	for _, r := range reports {
		if r.Node != node || r.Host == nil || r.Host.Unready == nil || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		for _, c := range r.Host.Unready.Causes {
			if c.Tenant != tenant || c.App != app || c.Task != task || c.Code == "" {
				continue
			}
			switch c.Code {
			case observability.CodeVolumeUnavailable:
				return volumeUnavailable
			case observability.CodeDiskFull:
				return "no space left on device"
			case observability.CodeContainerPaused:
				return "the container is paused; resume it on the server"
			case observability.CodeContainerDead:
				return "the container is dead (its removal failed); deploy again or take the app down"
			}
			return c.Code
		}
	}
	return ""
}

// restartWaiting is why the Task of a restart that has not ended is not
// running, from what its server reports; "" when no server says.
func restartWaiting(reports []observability.Report, now uint64, tenant, app, key string) string {
	task := strings.TrimPrefix(key, "workload/task/"+tenant+"/"+app+"/")
	for _, r := range reports {
		if why := startFailure(reports, now, tenant, app, task, r.Node); why != "" {
			return why
		}
	}
	return ""
}

// exitsAfterStart reads the newest generation a server reports for step.
func exitsAfterStart(reports []observability.Report, now uint64, step, node string) string {
	var task *observability.Task
	for _, r := range reports {
		if r.Node != node || r.Task == nil || r.Task.Key != step || !access.FreshMillis(r.At, now, observability.MaxAge) {
			continue
		}
		if task == nil || r.Task.Generation > task.Generation {
			task = r.Task
		}
	}
	if task == nil {
		return ""
	}
	restarts := task.Fact.RestartCount
	switch {
	case task.ExitCode != nil && *task.ExitCode != 0:
		why := fmt.Sprintf("exits right after start: code %d", *task.ExitCode)
		if *task.ExitCode == 137 {
			why += " (killed, usually out of memory)"
		}
		if restarts > 0 {
			why += fmt.Sprintf(", restarted %d times", restarts)
		}
		return why
	case task.Fact.State == "restarting" && restarts > 0:
		return fmt.Sprintf("keeps exiting after start, restarted %d times", restarts)
	}
	return ""
}
