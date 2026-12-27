<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/cluster/seafield-cluster-logo-on-dark-512.png">
    <img src="docs/brand/cluster/seafield-cluster-logo-512.png" width="260" alt="Seafield Cluster">
  </picture>
</p>

# Seafield Cluster

[![CI](https://github.com/jay94ks/seafield/actions/workflows/ci.yml/badge.svg)](https://github.com/jay94ks/seafield/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/jay94ks/seafield?include_prereleases&sort=semver)](https://github.com/jay94ks/seafield/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/jay94ks/seafield.svg)](https://pkg.go.dev/github.com/jay94ks/seafield)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

**Seafield Cluster** deploys and runs Docker container apps across a small group of your own servers.
You describe an app once in a Compose-style `app.yaml`, and Seafield Cluster places its services on servers, wires up networks,
volumes and secrets, and keeps them running.

[FAQ](docs/FAQ.md) · [한국어 README](README.ko.md)

> **Status: 0.1.2.x development pre-releases on top of 0.1.0.** Formal releases are `major.minor.build`; four-part
> versions such as `0.1.2.30` are GitHub pre-releases that build up features and fixes for the next formal release.
> A change of `major.minor` may break compatibility of the cluster protocol or stored data, but stored state is still
> converted in place, never by re-creating the cluster. Builds within one `major.minor` stay compatible and upgrade
> in place, node by node.
>
> **The current released version is on the [`release/0.1.2.x`](https://github.com/jay94ks/seafield/tree/release/0.1.2.x) branch.** This branch, `main`, is the next
> version, 0.2, in development.

## Features

- **One file per app.** A Compose-style `app.yaml` names services, placement, networks, volumes, secrets and the
  deployment policy.
- **Multi-tenant.** Workspaces (tenants) with users, roles and per-tenant budgets. Every request is authenticated
  and authorized by the cluster.
- **Raft-backed control plane.** Each server runs one `sfcd`; cluster state is agreed with Raft, and servers talk
  over SFCP, an authenticated QUIC protocol.
- **Batteries included.** Built-in image registry and builds, HTTP ingress with certificates, overlay
  networks between servers, Git-driven continuous deployment, and lifecycle checks written in Go.
- **External ingress gateways.** A server outside an app's network (for example a small VPS) can serve its routes
  with a limited, per-route grant instead of joining the network.
- **Safe redeploys.** Rolling and surge redeploys by default; `sfcli app deploy --replace-all` stops and restarts
  apps whose services depend on each other across servers in one ordered wave, and `app diff` warns about it first.
- **Storage without hand-made paths.** Node storage roots are created when missing (with a warning and confirmation
  for the system disk), and the web UI picks folders from the server instead of typing paths.
- **CLI and web UI.** `sfcli` for scripts and terminals, `sfc-web` for a browser dashboard.

## Components

| Binary | Role |
|---|---|
| `sfcd` | Server agent. One per server: cluster membership, state, Docker and host resources |
| `sfcli` | Command-line client. Talks to a local or remote `sfcd` |
| `sfc-web` | Web UI daemon. Runs as a managed app on a server and calls `sfcd` with each user's own session |

## In production: a home lab behind one VPS

![Home lab deployment: four P330 Tiny servers and a workstation on a private LAN behind a NAT router, with a public VPS as the ingress node](docs/architecture/images/home-lab-deployment.png)

The author's own cluster runs on this setup and hosts real workloads:

- **Four Lenovo P330 Tiny servers** on a private home LAN are the Raft voters and run the apps.
- **The home network has no inbound ports.** It sits behind a consumer router (DHCP, NAT, firewall) on a 1 Gbps line.
- **A small public VPS is the only public address.** It joins the cluster as a non-voting ingress node with
  `dial: false`, terminates HTTP/HTTPS for outside users and serves app routes through a limited,
  per-route gateway grant, without joining the apps' networks.
- **The home servers dial out to the VPS.** SFCP sessions are opened from inside the LAN (the reverse tunnel in the
  figure) and carry traffic both ways, so no port forwarding or VPN is needed.
- **A workstation on the same LAN** runs `sfcli` and the build/signing tools.

## Quick start

Requirements: Linux (amd64 or arm64; Ubuntu LTS is the tested target) and UDP port 7443 open between servers.
Containers run on the Seafield engine (`sfed`), which ships inside the `sfcd` package; Docker is not needed.

```sh
# Download the .deb packages for your architecture from the latest release, then:
# (keep sfcli at the same version as the servers; an older sfcli is refused with a version notice)
sudo apt install ./sfcli_<version>_amd64.deb ./sfcd_<version>_amd64.deb
sfcli identity create /etc/sfc/admin-identity
sfcd --config /etc/sfc/node.yaml check
```

The full walk-through, from a single-server cluster to adding and removing servers, is in
[docs/start/cluster.md](docs/start/cluster.md). A complete example app (PHP + MySQL) is in [docs/examples](docs/examples/README.md).

## Documentation

| Topic | Where |
|---|---|
| Getting started | [docs/start/cluster.md](docs/start/cluster.md) |
| Frequently asked questions | [FAQ](docs/FAQ.md) |
| CLI reference | [docs/cli](docs/cli/README.md) |
| `app.yaml` and cluster settings | [docs/architecture/app-and-cluster-spec.md](docs/architecture/app-and-cluster-spec.md) |
| Configuration | [docs/configuration/cli.md](docs/configuration/cli.md) |
| API and protocol | [docs/reference](docs/reference/README.md), [SFCP](docs/protocol/sfcp.md) |
| Architecture | [docs/architecture](docs/architecture/README.md) |

Documentation is written in Korean for now.

## Building from source

```sh
git clone https://github.com/jay94ks/seafield.git
cd seafield
make            # builds bin/sfcd, bin/sfcli, bin/sfc-web (with the web UI)
make test       # unit tests
```

Go 1.27 and Node.js 22 are required. See [CONTRIBUTING.md](CONTRIBUTING.md) for the development workflow.

## Contributing

Bug reports, ideas and pull requests are welcome. Please read [CONTRIBUTING.md](CONTRIBUTING.md) and our
[Code of Conduct](CODE_OF_CONDUCT.md) first. To report a security issue, follow [SECURITY.md](SECURITY.md) and
do not open a public issue.

## License

Seafield Cluster is licensed under the [Apache License 2.0](LICENSE). Modified third-party code under `3rd-party/` keeps its
own license, and the Seafield container engine under `seafield/` is a patch set on Apache-2.0 [moby/moby](https://github.com/moby/moby); see [NOTICE](NOTICE). Each release ships `THIRD_PARTY_NOTICES` and an SPDX SBOM.
