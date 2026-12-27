// SPDX-License-Identifier: Apache-2.0

package server

// Coordinator tools: one app and its tasks. One line per tool; see ai_tools.go
// for the fields and R19 for the rules.
var aiToolsApp = []aiToolDef{
	{Name: "app_tasks", Desc: "Containers (tasks) of one app.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/tasks", Props: afterQ},
	{Name: "app_secrets", Desc: "An app's own secret scope: short names, kinds, key names and status. Never values.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/vault/apps/{app}"},
	{Name: "app_secret_resolve", Desc: "Where an unscoped secret (or group) reference of an app is found, app → tenant → cluster, and why. Never values.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/vault/apps/{app}/resolve", Props: map[string]any{"secret": str("secret name"), "group": str("group name (instead of secret)")}},
	{Name: "app_operation", Desc: "One app operation's progress and result.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/operations/{id}"},
	{Name: "app_source", Desc: "The running app.yaml of an app (secret-like values masked).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/source", Props: map[string]any{"version": integer("app version (default: current)")}},
	{Name: "app_revisions", Desc: "Version history of an app.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/revisions", Props: afterQ},
	{Name: "app_history_status", Desc: "Whether the old records of a taken-down app can be collected now, and if not why.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/history-status"},
	{Name: "app_cd", Desc: "Automatic deployment (CD) state of an app: candidate, pause, last sync.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/cd"},
	{Name: "app_cd_history", Desc: "Automatic deployment history of an app.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/cd/history", Props: afterQ},
	{Name: "app_relocation_check", Desc: "Whether an app's tasks can move to other nodes.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/relocation-check"},
	{Name: "app_stored_logs", Desc: "What each node's log store keeps for an app (or one service): container, task key, lines, size; includes containers that are gone.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/logs/stored", Props: map[string]any{"app": str("app name"), "service": str("service name")}, Required: []string{"app"}},
	{Name: "task_detail", Desc: "One task's detail: state, restarts, last exit code, placement.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/task", Props: sel, Required: []string{"service"}},
	{Name: "task_history", Desc: "One task's recent state changes and exits.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/task/history", Props: sel, Required: []string{"service"}},
	{Name: "task_stats", Desc: "One task's CPU and memory samples.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/task/stats", Props: sel, Required: []string{"service"}},
	{Name: "task_restart", Desc: "Restart one task of an app.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/apps/{app}/task/restart",
		Props: sel, Required: []string{"service", "instance"},
		Title: "{app}의 {service} 작업 다시 시작", Action: "restart-task", Target: "app/{app}"},
	{Name: "app_cd_sync", Desc: "Deploy an app's automatic deployment candidate now.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/apps/{app}/cd/sync",
		Title: "{app} 자동 배포 후보 지금 배포", Action: "sync-app", Target: "app/{app}"},
	{Name: "app_cd_pause", Desc: "Pause an app's automatic deployment.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/apps/{app}/cd/pause",
		Title: "{app} 자동 배포 멈추기", Action: "pause-app-cd", Target: "app/{app}"},
	{Name: "app_cd_resume", Desc: "Resume an app's paused automatic deployment.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/apps/{app}/cd/resume",
		Title: "{app} 자동 배포 다시 켜기", Action: "resume-app-cd", Target: "app/{app}"},
	// A kept standalone's CD (progressive app), by the standalone's name.
	{Name: "standalone_cd", Desc: "Automatic deployment (CD) state of a kept standalone container: candidate, pause, last sync.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone/{name}/cd"},
	{Name: "standalone_cd_history", Desc: "Automatic deployment history of a kept standalone container.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone/{name}/cd/history", Props: afterQ},
	{Name: "standalone_cd_changes", Desc: "What a kept standalone container's CD candidate changes against the running commit.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone/{name}/cd/changes"},
	{Name: "standalone_cd_approvers", Desc: "Who may approve or reject a kept standalone container's CD candidates.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone/{name}/cd/approvers"},
	{Name: "standalone_cd_sync", Desc: "Deploy a kept standalone container's automatic deployment candidate now.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/standalone/{name}/cd/sync",
		Title: "{name} 단독 컨테이너 자동 배포 후보 지금 배포", Action: "sync-app", Target: "standalone/{name}"},
	{Name: "standalone_cd_pause", Desc: "Pause a kept standalone container's automatic deployment.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/standalone/{name}/cd/pause",
		Title: "{name} 단독 컨테이너 자동 배포 멈추기", Action: "pause-app-cd", Target: "standalone/{name}"},
	{Name: "standalone_cd_resume", Desc: "Resume a kept standalone container's paused automatic deployment.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/standalone/{name}/cd/resume",
		Title: "{name} 단독 컨테이너 자동 배포 다시 켜기", Action: "resume-app-cd", Target: "standalone/{name}"},
}
