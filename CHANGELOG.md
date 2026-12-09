# Changelog

All notable changes to Seafield Cluster are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). Only a major version may break compatibility of the cluster protocol or
stored data; minor versions and builds within one major stay compatible, and
nodes of different builds in one cluster agree on the features they share.

## [0.1.2.1] - 2026-12-10

- VPS join: a joining server waits until it has caught up instead of timing out, and `sfcd` stays enabled on it.
- A VPS whose creation failed is deleted automatically; deleting a server that is still joining aborts the join first.
- New: `sfcli vps retry-join` and `sfcli vps login`, with matching web actions, and a drain button on the web node page.
- Aborting a join and the automatic delete take effect once every voting node runs 0.1.2.1.

## [0.1.1] - 2026-12-09

- Web UI: creating a VPS no longer fails with HTTP 400 about a missing `expected` revision.

## [0.1.0] - 2026-12-09

First public release.

- Packages: `.deb` and `.tar.gz` for linux/amd64 and linux/arm64. `sfcd` bundles the Seafield engine (`sfed`) with
  its containerd and runc, so servers need no Docker. Signed `SHA256SUMS` and a signed manifest of the installed
  binaries' digests come with every release.
- Cluster: Raft control plane over SFCP (authenticated QUIC), joining, removing and re-keying nodes, node-by-node
  upgrades within a major version, cluster backup and restore.
- Apps: Compose-style `app.yaml`, multi-node placement, rolling and surge redeploys, volumes, app/tenant/cluster
  scoped secrets, built-in registry and image builds.
- Networking: overlay networks between servers, virtual bridges between networks, per-app egress allowlists,
  in-network DNS, and an HTTP ingress with automatic certificates.
- Tenants, users, roles, approvals and quotas; the `sfcli` command line and the `sfc-web` web UI.
