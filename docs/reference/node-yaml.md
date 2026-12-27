# node.yaml

`node.yaml` is the configuration of one server, read by `sfcd`. The package's
service reads `/etc/sfc/node.yaml`. Check a file with
`sfcd --config /etc/sfc/node.yaml check`. An unknown key is refused.

```yaml
version: 1
name: node-a
data: /var/lib/sfc
listen: "192.0.2.11:7443"
containers:
  enabled: true
```

## Server

| Key | Meaning | When left out |
|---|---|---|
| `version` | Format of the file. `1`. | required |
| `name` | Name of the server in the cluster: lowercase letters, digits and hyphens. | required |
| `id` | Another spelling of `name`. Use only one of them. | |
| `data` | State directory. The server's identity is `data/identity`, stored data goes to the sibling `data-storage`. | required |
| `listen` | Address and UDP port other servers use to reach this one. | required |
| `bind` | Address to open when the server does not have `listen` itself (behind NAT). | `listen`; after 30 seconds, all interfaces on the same port |
| `socket` | Local management socket. | `/run/sfcdp.sock` |
| `dial` | `false`: never connect to other servers, only use the connections they open. For a public server in front of servers behind NAT. | `true` |
| `standby` | `true`: this sfcd waits beside another cluster's sfcd on the same server. It starts only its own data folder, port and Raft, and holds off the engine, devices, ingress, firewall, web and shell and every job that writes outside this cluster. The rest of the file holds the final settings: turn `standby` off and restart to use them. While a standby sfcd has started, `sfcd cutover close` must be run after the old cluster's networks, volumes and apps are adopted; until then the sweep of idle sfc devices and engine networks stays off. Volume work recorded while the node waited (backups, restores, volume creations and deletions of this node) is carried out when standby is turned off; the first pass after that logs how much of each waits. | `false` |

## Containers and ingress

| Key | Meaning | When left out |
|---|---|---|
| `containers.enabled` | Run app containers on this server. | `false` |
| `containers.root` | Tenants whose containers may run as root here; `"*"` for all. The cluster cannot grant more than this list. | no root containers |
| `engine.build` | `false` turns image builds off on this server. | builds on |
| `engine.logs.quiet` | How long to wait after the last log line before telling followers (`10ms` to `10s`). | `500ms` |
| `engine.logs.wait` | Longest wait while lines keep coming (`quiet` to `1m`). | `5s` |
| `engine.logs.size` | Size of one container's log queue (`256KiB` to `4GiB`). | `64MiB` |
| `ingress.enabled` | Serve ingress traffic on this server. | `false` |

### Gateways

`ingress.gateways` has two sides, `external` and `local`, each with the same
keys.

| Key | Meaning |
|---|---|
| `ingress.gateways.external.enabled` | Open the external gateway. |
| `ingress.gateways.external.addresses` | Addresses of the gateway. |
| `ingress.gateways.external.ports` | Ports it may listen on. |
| `ingress.gateways.external.sources` | Client networks allowed, such as `10.0.0.0/8`. |
| `ingress.gateways.external.listeners.id` | Name of a listener. |
| `ingress.gateways.external.listeners.address` | Address and port of the listener. |
| `ingress.gateways.external.listeners.tls` | Serve HTTPS with the certificate linked to each host name. |
| `ingress.gateways.external.listeners.shared` | Not set in `node.yaml`; refused if given. |
| `ingress.gateways.external.listeners.http3` | Serve HTTP/3 too. |
| `ingress.gateways.local.enabled` | Open the local gateway. |
| `ingress.gateways.local.addresses` | Addresses of the gateway. |
| `ingress.gateways.local.ports` | Ports it may listen on. |
| `ingress.gateways.local.sources` | Client networks allowed. |
| `ingress.gateways.local.listeners.id` | Name of a listener. |
| `ingress.gateways.local.listeners.address` | Address and port of the listener. |
| `ingress.gateways.local.listeners.tls` | Serve HTTPS. |
| `ingress.gateways.local.listeners.shared` | Not set in `node.yaml`; refused if given. |
| `ingress.gateways.local.listeners.http3` | Serve HTTP/3 too. |

See [ingress gateways](ingress-gateways.md).

### Ingress limits

`0` or leaving a key out keeps the default.

| Key | Meaning | Range |
|---|---|---|
| `ingress.limits.maxRequests` | Requests one ingress serves at once on this server. | up to 1024 |
| `ingress.limits.maxConnections` | Connections of one ingress. | up to 4096 |
| `ingress.limits.queueLength` | Requests that may wait for a free slot; `-1` turns the queue off. Default 256. | up to 4096 |
| `ingress.limits.queueWait` | Longest one request waits. Default `3s`. | up to `1m` |
| `ingress.limits.l4Connections` | Connections of a TCP, UDP or passthrough port. Default 1024. | up to 1048576 |
| `ingress.limits.l4PerClient` | The same, per client. Default 64. | up to 65536 |
| `ingress.limits.udpFlows` | UDP flows. Default 4096. | up to 1048576 |
| `ingress.limits.realtimeMemoryMiB` | Memory the open realtime connections (event streams, upgraded connections) may take; each counts as 128 KiB. Default 64. | up to 4096 |
| `ingress.limits.realtimeDiskMiB` | Disk that holds what realtime receivers have not taken. Default 512. | up to 65536 |
| `ingress.limits.realtimeConnectionDiskKiB` | The same for one connection, both directions together. Default 1024. | up to 65536 |
| `ingress.limits.ordinaryStreams` | Most streams that carry backend connection data between this server and another. Default 8. | up to 16 |
| `ingress.limits.realtimeStreams` | Most streams that carry the data of event streams and upgraded connections between this server and another. Default 2. | up to 8 |
| `ingress.limits.udpPPS` | UDP packets per second per flow. Default 2000. | up to 1048576 |

## Resources

| Key | Meaning | When left out |
|---|---|---|
| `logs.limit` | Disk for container logs: a percentage of the disk or a size. The logs of containers gone longest are removed first. | `5%`, between 1GiB and 20GiB |
| `logs.keep` | How long the log of a removed container is kept: `168h`, `7d` or `forever`. | `7d` |
| `memory.daemons` | Memory `sfcd` and `sfed` may use before the kernel slows them: percentage or size. | `10%` |
| `memory.reserve` | Memory kept for the system, which apps cannot reserve: at most `50%`, at least `128MiB`, never more than half. | `12%`, at least 384MiB or a quarter of RAM |
| `memory.workloadSwap` | Swap all apps may use together: `1%` to `100%`, or at least `64MiB`. | `50%` |

## Diagnostics

| Key | Meaning | When left out |
|---|---|---|
| `diagnostics.enabled` | Allow detailed diagnostic reads and debug logs. | `false` |
| `diagnostics.debug` | Features logged at debug level, or `all`. | none |
| `diagnostics.size` | Log kept in memory (`1MiB` to `64MiB`). | `8MiB` |
| `diagnostics.last` | Write the newest 1MiB to `data/logs/sfcd-last.jsonl` when `sfcd` stops. | `false` |

## Firewall and node shell

| Key | Meaning | When left out |
|---|---|---|
| `firewall.enabled` | Let `sfcd` control the inbound firewall (iptables-nft). Off: `sfcd` leaves iptables alone. See [node firewall](node-firewall.md). | `false` |
| `firewall.open` | Ports that stay open whatever rules are set, as `tcp/22` or `tcp/22 from 192.168.1.0/24`. At most 32. | `tcp/22`; `[]` keeps none |
| `shell.ssh` | The server's own SSH address, used by [node shell](node-shell.md). | `127.0.0.1:22` |
| `shell.hostkey` | The SSH server's public host key file. | `/etc/ssh/ssh_host_ed25519_key.pub` |
| `shell.home` | Home of the `sfc-shell` account. | `/var/lib/sfc-shell` |
| `shell.sudoers_dir` | Where its sudo rules are written. | `/etc/sudoers.d` |

## Web UI

| Key | Meaning | When left out |
|---|---|---|
| `cluster_apps.web.enabled` | Run the web UI on this server. Use one server. | `false` |
| `cluster_apps.web.seal` | File with the web UI's seal key. Without it, AI, DNS, certificate automation and notifications are off. | |
| `cluster_apps.web.uid` | Non-root user the container runs as. | `10001` |
| `cluster_apps.web.port` | Open this TCP port to the web UI before any ingress route exists. Must differ from the `listen` port. | closed |

## External secret stores and credentials

Files named here are read on this server; keep them private. Relative paths
are taken from the directory of `node.yaml`.

`login` stores user passwords and token verifiers in an external Vault
instead of the cluster's own store.

| Key | Meaning |
|---|---|
| `login.profile` | Name of the backend (not `builtin`). |
| `login.address` | HTTPS address of the Vault. |
| `login.mount` | KV mount. |
| `login.namespace` | Vault namespace, optional. |
| `login.ca` | CA file of the Vault. |
| `login.token_file` | File with the token. |

`vaults` lists stores for app secret values, at most 64.

| Key | Meaning |
|---|---|
| `vaults.mode` | `vault` (default) or `local-file`. |
| `vaults.root` | Directory of a `local-file` store. |
| `vaults.realm` | Realm it serves. |
| `vaults.profile` | Name of the store, unique within the realm. |
| `vaults.address` | HTTPS address of the Vault. |
| `vaults.mount` | KV mount. |
| `vaults.prefix` | Path prefix for values. |
| `vaults.namespace` | Vault namespace, optional. |
| `vaults.ca` | CA file of the Vault. |
| `vaults.token_file` | File with the token. |
| `vaults.values` | Holds secret values. |
| `vaults.verifiers` | Holds password verifiers. |

`git` lists credentials for app sources in Git, `cas` the certificate
authorities trusted when a tenant calls a service.

| Key | Meaning |
|---|---|
| `git.tenant` | Tenant that may use the credential. |
| `git.profile` | Name of the credential. |
| `git.repository` | Repository it is for. |
| `git.username` | User name. |
| `git.password_file` | File with the password or token. |
| `git.ca` | CA file of the Git server, optional. |
| `cas.tenant` | Tenant that trusts the authority. |
| `cas.ca` | CA file. |
