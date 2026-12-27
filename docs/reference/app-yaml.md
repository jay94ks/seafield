# app.yaml

`app.yaml` describes one app: its services and the networks, volumes and
secrets they use. It uses a subset of the Compose format, with Seafield
settings under `x-sfc`. Check a file with `sfcli app check -f app.yaml`, see
what would change with `sfcli app diff`, and deploy it with `sfcli app deploy`.
There is a complete [example](../examples/php-mysql/app.yaml).

```yaml
name: hello
services:
  web:
    image: docker.io/library/nginx:1.27
    user: "10001:10001"
    cpus: 0.5
    mem_limit: 128m
    x-sfc:
      node: node-a
      ready: {http: /, port: 8080}
```

Rules for the whole file:

- One YAML document. No anchors, aliases or merge keys (`<<`).
- No variable substitution: a value may not contain `$` (lifecycle script
  sources excepted).
- An unknown key is refused.
- The tenant is not in the file. It comes from your context or `--tenant`.

## Top level

| Key | Meaning |
|---|---|
| `name` | Name of the app. |
| `services` | The services, by name. At least one. |
| `networks` | Networks the services attach to. They must already exist in the tenant. |
| `volumes` | Volumes the services mount. |
| `secrets` | Secrets the services mount. |
| `x-sfc` | [App settings](#app-settings). |

## Services

| Key | Meaning |
|---|---|
| `services.image` | Container image. Required. A tag is resolved when containers are created. |
| `services.command` | Command, as a list. |
| `services.entrypoint` | Entry point, as a list. |
| `services.working_dir` | Absolute working directory. |
| `services.environment` | Environment variables. |
| `services.user` | `UID:GID` with numbers other than 0, or `root` (the server and the cluster must both allow it). |
| `services.init` | Run a small init process as PID 1. |
| `services.read_only` | Read-only root filesystem. Always on, except for `root`. |
| `services.cap_drop` | Leave out: all capabilities are dropped (`root` keeps the engine's default set, less two). |
| `services.security_opt` | Leave out: `no-new-privileges` is set, except for `root`. |
| `services.cpus` | CPU limit, such as `0.5`. |
| `services.mem_limit` | Memory limit, at least 16MiB, such as `256m`. |
| `services.tmpfs` | Temporary directories, such as `/tmp:size=16m,mode=1777`. |
| `services.stop_signal` | Signal sent to stop the container. |
| `services.stop_grace_period` | Time to stop before it is killed, such as `30s`. |
| `services.labels` | Labels on the container. |
| `services.dns` | Extra upstream DNS servers for this service. |
| `services.dns_search` | DNS search domains. |

### Published ports

| Key | Meaning |
|---|---|
| `services.ports.name` | Name of the port. |
| `services.ports.target` | Port in the container. |
| `services.ports.published` | Port on the server. |
| `services.ports.host_ip` | Server address to publish on. |
| `services.ports.protocol` | `tcp` or `udp`. |
| `services.ports.mode` | Publishing mode, as in Compose. |
| `services.ports.app_protocol` | Application protocol, such as `http`. |

For web traffic, use [ingress](#ingress) rather than published ports.

### Order, health and logs

| Key | Meaning |
|---|---|
| `services.depends_on.condition` | `service_started`, `service_healthy` (that service needs a health or ready check) or `service_completed_successfully`. |
| `services.healthcheck.test` | Health command, as in Compose. |
| `services.healthcheck.interval` | Time between checks. |
| `services.healthcheck.timeout` | Time one check may take. |
| `services.healthcheck.retries` | Failures before unhealthy. |
| `services.healthcheck.start_period` | Time after start in which failures do not count. |
| `services.healthcheck.start_interval` | Time between checks in that period. |
| `services.healthcheck.disable` | Turn the image's check off. |
| `services.logging.driver` | `local` or `json-file`. |
| `services.logging.options` | `max-size`, `max-file`, `compress`. |

### Networks, volumes and secrets of a service

| Key | Meaning |
|---|---|
| `services.networks.ipv4_address` | Fixed IPv4 address on that network. |
| `services.networks.ipv6_address` | Fixed IPv6 address. |
| `services.networks.aliases` | Names other services find it by, at most 32. |
| `services.volumes.type` | `volume`. Only named volumes can be mounted. |
| `services.volumes.source` | Name under `volumes`. |
| `services.volumes.target` | Absolute path in the container. |
| `services.volumes.read_only` | Mount read-only. |
| `services.secrets.source` | Name under `secrets`. |
| `services.secrets.target` | File in the container. |
| `services.secrets.uid` | Owner of the file. |
| `services.secrets.gid` | Group of the file. |
| `services.secrets.mode` | File mode, such as `"0400"`. |

Mount targets must not overlap.

### Seafield settings of a service

| Key | Meaning |
|---|---|
| `services.x-sfc.node` | Server the service runs on. |
| `services.x-sfc.nodes` | Run one or more copies on each of these servers. Not with `node`. |
| `services.x-sfc.per_node` | Copies on each server of `nodes`, at most 128 copies in all. |
| `services.x-sfc.ready` | `healthcheck`, or an HTTP check as below. |
| `services.x-sfc.ready.http` | Path to request. |
| `services.x-sfc.ready.port` | Port to request. |
| `services.x-sfc.ready.timeout` | Time to wait for the answer. |
| `services.x-sfc.secrets.from` | Secrets or groups whose keys become files: `NAME`, `group/NAME`, with an optional `app/`, `tenant/` or `cluster/` scope. |
| `services.x-sfc.secrets.env.source` | Name under `secrets`, put into an environment variable. |
| `services.x-sfc.secrets.env.name` | Name of that variable. |
| `services.x-sfc.secrets.socket` | Secrets the container reads over a socket, approved separately. |
| `services.x-sfc.lifecycle` | Checks of this service. See the [lifecycle example](../examples/php-mysql/lifecycle.example.app.yaml). |
| `services.x-sfc.logs.keep` | How long logs of removed containers are kept: `7d`, `168h` or `forever`. |
| `services.x-sfc.wait_for.app` | `wait_for` lists services of the same tenant that must be up before the server restarts this one by itself; with it, the container is also restarted after it exits with an error (at most 8). App of the awaited service, default: this app. |
| `services.x-sfc.wait_for.service` | The awaited service. |
| `services.x-sfc.wait_for.condition` | `service_healthy` (default) or `service_started`. |

## Networks, volumes and secrets

| Key | Meaning |
|---|---|
| `networks.name` | Name of the existing network, when it differs from the key. |
| `networks.external` | `true`. App files only refer to existing networks. |
| `volumes.name` | Name of the volume. |
| `volumes.external` | The volume already exists; the app does not create or delete it. |
| `volumes.driver` | Leave out. |
| `volumes.x-sfc.node` | Server the volume lives on. |
| `volumes.x-sfc.uid` | Owner of the data directory. |
| `volumes.x-sfc.gid` | Group of the data directory. |
| `volumes.x-sfc.mode` | Mode of the data directory. |
| `volumes.x-sfc.size` | Size, such as `2GiB`. |
| `secrets.file` | File next to `app.yaml` holding the value. |
| `secrets.name` | Name of an existing secret, when it differs from the key. |
| `secrets.external` | The secret already exists. |
| `secrets.x-sfc.key` | Key to read from the secret. |

## App settings

| Key | Meaning |
|---|---|
| `x-sfc.lifecycle` | Scripts, templates and checks shared by services. |
| `x-sfc.logs.keep` | Log retention for every service. |
| `x-sfc.dns.upstreams` | Upstream DNS servers added after the cluster's and the tenant's. |
| `x-sfc.dns.deny` | Upstream DNS servers this app does not use. |
| `x-sfc.egress` | Outside addresses and domains the app may connect to. |

### Ingress

`x-sfc.ingress` is a list of routes.

| Key | Meaning |
|---|---|
| `x-sfc.ingress.host` | Host name. |
| `x-sfc.ingress.path` | Path prefix. Default `/`. |
| `x-sfc.ingress.ports` | Listening ports. Default 80 and 443. |
| `x-sfc.ingress.aliases` | Further host names. |
| `x-sfc.ingress.service` | Service that receives the requests. |
| `x-sfc.ingress.port` | Its port. |
| `x-sfc.ingress.network` | Network used to reach it. |
| `x-sfc.ingress.health` | Path used to check the backends. |
| `x-sfc.ingress.node` | Server that serves the route. |
| `x-sfc.ingress.gateway` | `external` or `local` gateway of that server. |
| `x-sfc.ingress.weight` | Share when two routes have the same address. |
| `x-sfc.ingress.balance` | How requests are spread over backends. |
| `x-sfc.ingress.limits.timeout` | Time one request may take. Default `30s`. |
| `x-sfc.ingress.limits.idle` | Time a connection may be idle. Default `60s`. |
| `x-sfc.ingress.limits.response` | Time to wait for the response header. Default `10s`. |
| `x-sfc.ingress.limits.body` | Largest request body. Default `8MiB`. |
| `x-sfc.ingress.limits.requests` | Requests at once. Default 64. |
| `x-sfc.ingress.errors.match` | `errors` lists what to answer instead of an error on this route (see [ingress errors](ingress-errors.md)). Errors the rule answers, such as `5xx`, `disabled` or `no-target`. |
| `x-sfc.ingress.errors.static.status` | Status of a fixed page. |
| `x-sfc.ingress.errors.static.contentType` | Its content type. |
| `x-sfc.ingress.errors.static.body` | Its text, at most 64 KiB. |
| `x-sfc.ingress.errors.service` | Or a service of this app that answers. |
| `x-sfc.ingress.errors.port` | Its port. |
| `x-sfc.ingress.errors.to` | Or `app/NAME/SERVICE:PORT` of the same tenant, or `@seafield` for the built-in error page. |

### Continuous deployment

With `x-sfc.cd`, the cluster follows a Git branch. Deploying without the block
turns it off.

| Key | Meaning |
|---|---|
| `x-sfc.cd.repository` | Git repository. |
| `x-sfc.cd.branch` | Branch. |
| `x-sfc.cd.path` | File in the repository. |
| `x-sfc.cd.credential` | Name of a `git` credential in [node.yaml](node-yaml.md). |
| `x-sfc.cd.poll` | How often the branch is checked. Default `1m`. |
| `x-sfc.cd.sync` | `manual` (a person approves each commit, the default) or `auto`. |
| `x-sfc.cd.drift` | `report` (default) or `reconcile` changes made outside Git. |
| `x-sfc.cd.prune` | Remove services that disappear from the file. |
