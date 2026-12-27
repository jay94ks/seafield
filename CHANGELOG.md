# Changelog

All notable changes to Seafield Cluster are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). A change of `major.minor` may break compatibility of the cluster protocol
or stored data (stored state is converted in place); builds within one `major.minor` stay compatible, and nodes of
different builds in one cluster agree on the features they share. Four-part versions (`0.1.2.x`) are development
pre-releases on the way to the next formal release.

## [Unreleased] - 0.1.2.x development pre-releases

This branch is at 0.1.2.84. Versions after 0.1.2.50 have no published packages yet; build them from this source.

### Apps and deployments
- `sfcli build FOLDER -t REPOSITORY[:TAG]` builds a local folder on a builder node and pushes it to the registry.
  Each build has its own network, and a `RUN` step reaches only what the tenant's `sfcli egress` list allows.
- `sfcli image push` sends an image of the local container engine to a built-in registry and resumes after an
  interruption.
- `x-sfc.wait_for` waits for a service before the server restarts a container by itself; lifecycle scripts of phase
  `exit` and inline `scripts:` work.
- Containers are started again after the engine stops or the server reboots, with retries when the first try fails.
- A new deploy can take over a deploy that is stuck. `app down` also ends for apps with several services behind the
  ingress.
- While a container is replaced, the ingress keeps using the running one until the new one is healthy. New images
  are fetched before anything stops.
- A deploy that a server has no room for is refused at once, with the reason.
- `--prune` removes services that left the file. A moved image tag or changed secrets and configuration replace a
  service side by side.

### Ingress and networking
- Routes and services can be added to or removed from an app's ingress while it keeps running.
- `errors:` on an ingress line answers with a fixed page or another service when the app fails, and
  `sfcli ingress maintenance` puts another app in for all addresses of an app.
- A route's `limits` apply to its traffic, including long requests and server-sent events.
- Connections between two servers share a few streams and resume after a break.
- `sfcli ingress health`, `sfcli dns records` and `sfcli ingress limits`.
- DNS keeps answering during deployments.

### Operations
- Memory limits of `sfcd`, `sfed` and the app containers take effect.
- A login lasts 30 minutes.
- Names of deleted registries and volumes can be used again.
- A disk that was taken out and put back is used again without a reboot.

### Earlier in 0.1.2.x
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
