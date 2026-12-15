# Changelog

All notable changes to Seafield Cluster are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). A change of `major.minor` may break compatibility of the cluster protocol
or stored data (stored state is converted in place); builds within one `major.minor` stay compatible, and nodes of
different builds in one cluster agree on the features they share. Four-part versions (`0.1.2.x`) are development
pre-releases on the way to the next formal release.

## [Unreleased] - 0.1.2.x development pre-releases

- Ingress: external gateway nodes serve an app's routes through a limited per-route backend grant, without joining
  the app network; a backend whose owner restarts is brought back instead of staying out of rotation.
- Deploy: `sfcli app deploy --replace-all` for apps with cross-server `depends_on` (one ordered stop/start wave);
  `app diff` reports when a rolling redeploy would be refused.
- sfcli: refusals carry a reason code, an older client is told to upgrade, versions show all four parts, and
  `op list` refreshes operation states from the server.
- Storage: node storage roots are created when missing (`node storage add --allow-system-disk` for the system disk);
  the web UI has a server folder picker backed by an admin-only directory listing.
- Web: fewer false warnings in the app configuration graph.
- Control plane: no busy loop while a failing step backs off; idle clusters write nothing to Raft.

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
