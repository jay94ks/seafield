# Start a cluster

This guide builds a cluster from one server, adds a second one, and removes it
again. The commands are run by a test on every change, so they match the
current version.

This is the guide for `main`, the next version in development. For the released version, use the guide on the
[`release/0.1.2.x`](https://github.com/jay94ks/seafield/tree/release/0.1.2.x) branch.

Examples use `192.0.2.11` for the first server (`node-a`) and `192.0.2.12` for
the second (`node-b`). Use your own addresses. Replace a value written as
`<NAME>` with the value an earlier command printed.

## Before you start

- Two Linux servers that reach each other on **UDP 7443**.
- The `sfcli` and `sfcd` packages of the same version on each server
  ([packages](../../packaging/README.md)):

  ```sh
  sudo apt install ./sfcli_<VERSION>_amd64.deb ./sfcd_<VERSION>_amd64.deb
  ```

- A root shell. Installing a package does not start anything.

`listen` in `node.yaml` is the address other servers use to reach this one. If
the server does not have that address itself (a public address behind NAT),
`sfcd` waits 30 seconds and then listens on the same port on all interfaces.
Set `bind` to choose the address it opens instead.

The examples turn containers off. To run apps on a server, set
`containers.enabled: true`.

## 1. Start the first server

On `node-a`, create the administrator's key. The command prints the public key.

<!-- test: node-a capture=ADMIN_PUBLIC_KEY -->
```sh
sfcli identity create /etc/sfc/admin
```

Write `/etc/sfc/node.yaml`:

<!-- test: node-a write=/etc/sfc/node.yaml -->
```yaml
version: 1
name: node-a
data: /var/lib/sfc
listen: "192.0.2.11:7443"
socket: /run/sfcdp.sock
containers:
  enabled: false
```

Check the file, then create the cluster. `init` prints the cluster ID
(`cluster`) and this server's key (`node_key`). Keep both.

<!-- test: node-a capture=cluster:CLUSTER_ID capture=node_key:NODE_A_KEY -->
```sh
sfcd --config /etc/sfc/node.yaml init --admin-public-key <ADMIN_PUBLIC_KEY> --request-id init-node-a
```

Start the services:

<!-- test: node-a start -->
```sh
systemctl enable --now sfed sfcd
```

## 2. Log in

Put the administrator's key in your wallet. The first import creates the wallet
and asks for a new password.

<!-- test: node-a -->
```sh
sfcli key import cluster-admin /etc/sfc/admin/key.pem
sfcli context add lab unix:///run/sfcdp.sock --user admin --wallet-key cluster-admin --key <NODE_A_KEY>
```

A context says how to reach a cluster. `--key` makes `sfcli` check that the
server that answers is the one you created. From another computer, use
`sfcp://192.0.2.11:7443` as the endpoint.

Register the first administrator, then log in:

<!-- test: node-a -->
```sh
sfcli enroll admin --key cluster-admin
sfcli login
sfcli whoami
sfcli node list
```

`node list` shows `node-a` as an active voter. A login expires after a few
minutes (`whoami` shows when); run `sfcli login` again.

## 3. Add a server

Do not run `init` on another server. It joins the cluster you have.

On `node-b`, create its key and write `/etc/sfc/node.yaml`. The private key
never leaves the server.

<!-- test: node-b capture=NODE_B_PUBLIC_KEY -->
```sh
sfcli identity create /var/lib/sfc/identity
```

<!-- test: node-b write=/etc/sfc/node.yaml -->
```yaml
version: 1
name: node-b
data: /var/lib/sfc
listen: "192.0.2.12:7443"
socket: /run/sfcdp.sock
containers:
  enabled: false
```

On `node-a`, register `node-b` and write its invitation:

<!-- test: node-a -->
```sh
sfcli node add node-b --endpoint 192.0.2.12:7443 --public-key <NODE_B_PUBLIC_KEY>
sfcli node invite node-b --out node-b.invitation.json
```

Copy the invitation to `node-b`:

<!-- test: node-b copy=node-b.invitation.json:/etc/sfc/node-b.invitation.json -->
```sh
scp node-b.invitation.json node-b:/etc/sfc/
```

On `node-b`, join and start the services. The key that signed the invitation is
`node-a`'s.

<!-- test: node-b -->
```sh
sfcd --config /etc/sfc/node.yaml join --cluster <CLUSTER_ID> --source-public-key <NODE_A_KEY> --invitation /etc/sfc/node-b.invitation.json
```

<!-- test: node-b start -->
```sh
systemctl enable --now sfed sfcd
```

The new server does not vote yet. When `node list --all` shows it as `ready`,
promote it:

<!-- test: node-a -->
```sh
sfcli login
sfcli node list --all
sfcli node promote node-b
sfcli node list --all
```

A change needs more than half of the voters. With two voters both must be up.
With three, one may be down, so add a third server the same way.

## 4. Remove a server

Keep the server you remove running until the removal ends. Stop or move its
apps first: removing a server does not move them, and a volume on that server
stays there.

See what the removal would leave, then remove the server:

<!-- test: node-a -->
```sh
sfcli login
sfcli node remove node-b --dry-run
sfcli node cordon node-b
sfcli node drain node-b
sfcli node remove node-b
sfcli node list --all
```

`node-b` is listed as `removed`. Now stop its services:

```sh
systemctl disable --now sfcd sfed
```

If a command is interrupted, do not send it again. Look it up and continue it
with the operation ID it printed:

```sh
sfcli op show <OPERATION_ID>
sfcli op resume <OPERATION_ID>
```

## Next

- [Deploy the example app](../examples/README.md)
- [Every command and option](../reference/cli/README.md)
