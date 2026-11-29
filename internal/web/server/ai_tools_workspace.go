// SPDX-License-Identifier: Apache-2.0

package server

// Coordinator tools: resources of one tenant. One line per tool; see ai_tools.go
// for the fields and R19 for the rules.
var aiToolsWorkspace = []aiToolDef{
	{Name: "apps_list", Desc: "Apps in a tenant with deployment state and health.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps", Props: afterQ},
	{Name: "tasks_list", Desc: "All containers (tasks) of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/tasks", Props: afterQ},
	{Name: "resources_list", Desc: "Shared resources of a tenant (networks, volumes, vault, registries…).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/resources", Props: afterQ},
	{Name: "networks_list", Desc: "Networks of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/networks", Props: afterQ},
	{Name: "volumes_list", Desc: "Data stores (volumes) of a tenant with size and placement.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/volumes", Props: afterQ},
	{Name: "volume_get", Desc: "One data store (volume) with its backups and users.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/volumes/{name}"},
	{Name: "volume_backups_list", Desc: "Backups of a tenant's data stores.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/volume-backups", Props: afterQ},
	{Name: "vault_list", Desc: "Secret vault entries of a tenant: paths, key names and access. Never values.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/vault", Props: afterQ},
	{Name: "lifecycles_list", Desc: "Lifecycle scripts of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/lifecycles", Props: afterQ},
	{Name: "routes_list", Desc: "ingress routes of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/routes"},
	{Name: "registries_list", Desc: "Image registries of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/registries"},
	{Name: "external_registries_list", Desc: "External image registry logins a tenant may use: its own and the cluster's (cluster true, disabled when the tenant turned it off), each with its reader node and latest pulls.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/external-registries"},
	{Name: "registry_ingress", Desc: "A registry's ingress mapping as it runs: the route on the mapped node (ready, error, listeners, failures), its recent failed requests, the tenant's ingress limits there, and the reason the node gave if the route could not open.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/registries/{id}/ingress"},
	{Name: "builds_list", Desc: "Image builds of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/builds"},
	{Name: "containers_list", Desc: "Every container of a tenant in one list: standalone ones (fixed, temp with expiry) and app tasks, with image, node, state, restarts and ingress route count. all=1 adds other users' temp containers.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/containers", Props: map[string]any{"all": str("1 to include other users' temp standalone containers")}},
	{Name: "app_history", Desc: "What anyone did to one app, newest first: web operations of every user (deploy, restart, sync, fixes) and sfcd's app revisions (CLI or automatic deploys), with who, when and the result.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/ops", Props: map[string]any{"limit": str("rows, 1..200 (default 50)"), "cursor": str("next from the previous page")}},
	{Name: "standalone_history", Desc: "What anyone did to one standalone container through the web, newest first, with who, when and the result.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone/{name}/ops", Props: map[string]any{"limit": str("rows, 1..200 (default 50)"), "cursor": str("next from the previous page")}},
	{Name: "standalone_list", Desc: "Single containers (standalone) of a tenant.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/standalone"},
	{Name: "volume_backup", Desc: "Start a backup of one data store (volume).", Kind: aiKindChange, Method: "POST", Path: "/api/v1/t/{t}/volumes/{name}/backups",
		Props: map[string]any{"app": str("app that owns the data store, if any")},
		Title: "{name} 데이터 저장소 백업", Action: "begin-volume-backup", Target: "volume/{name}"},
	{Name: "registry_sources_set", Desc: "Turn cluster registries off or back on for a tenant (only the changed ones): \"external/<id>\" (or a bare ID) for external_registries_list rows with cluster true, \"builtin/<id>\" for registries_list rows with cluster true. An image from a source turned off no longer resolves; running containers keep running.", Kind: aiKindChange, Method: "PATCH", Path: "/api/v1/t/{t}/registry-sources",
		Props: map[string]any{"disable": strList("cluster sources to turn off"), "enable": strList("cluster sources to turn back on")},
		Title: "{t} 테넌트의 클러스터 저장소 켜고 끄기", Action: "set-tenant-registry-sources", Target: "registry-sources/{t}"},
}
