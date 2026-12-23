<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli vpn

## sfcli vpn

```text
Usage: sfcli vpn COMMAND [options]

VPN access keys, virtual apps and client addresses

Commands:
  key         Register, list and revoke VPN access keys (the public half of a key pair made on your device)
  app         Declare, list and delete the tenant's virtual apps (the way a VPN client reaches a network)
  address     Reserve, release and list the client addresses of VPN keys
  config      Print the WireGuard settings of a virtual app for one of your keys
  server-key  Show, create, recreate or destroy the key of the VPN daemon on a node (system administrator)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli vpn COMMAND --help' for more about a command.
```

## sfcli vpn key

```text
Usage: sfcli vpn key COMMAND [options]

Register, list and revoke VPN access keys (the public half of a key pair made on your device)

Commands:
  add     Register a VPN access key (the output of `wg pubkey`, or a file holding it)
  list    List your VPN access keys: name, alias, public key, expiry
  revoke  Revoke a VPN access key: it stops attaching at once

Run 'sfcli vpn key COMMAND --help' for more about a command.
```

## sfcli vpn key add

```text
Usage: sfcli vpn key add PUBLIC_KEY --name NAME [options]

Registers the public key of a WireGuard key pair you made on your own device.
Only the public key is sent; the cluster never sees the private key. A key can
belong to one account only. An account holds at most 16.

Options:
  --account user          another user's (system administrator)
  --expires string        stop honouring the key after this long, such as 90d or 12h (default: never)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --label string          an alias to show in lists, such as the device
  --name name             the key's name (lowercase letters, digits and dashes)
```

## sfcli vpn key list

```text
Usage: sfcli vpn key list [options]

List your VPN access keys: name, alias, public key, expiry

Options:
  --account user  another user's (system administrator)
```

## sfcli vpn key revoke

```text
Usage: sfcli vpn key revoke NAME [--account NAME] [options]

Revoke a VPN access key: it stops attaching at once

Options:
  --account user          another user's (system administrator)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
```

## sfcli vpn app

```text
Usage: sfcli vpn app COMMAND [options]

A virtual app has no task and no image. It names the network a connected
client reaches, the address range its clients draw from, the accounts that may
connect, the nodes that accept connections (gateways) and may carry the
traffic (anchors), and the external addresses the clients may reach through
the tenant. Pass --tenant to name the tenant.

Commands:
  put     Declare a virtual app, or replace its declaration
  delete  Delete a virtual app (its reserved addresses must be released first)
  ls      List the virtual apps (--tenant T for one tenant)

Run 'sfcli vpn app COMMAND --help' for more about a command.
```

## sfcli vpn app put

```text
Usage: sfcli vpn app put APP --network NET --pool CIDR --users A,B --gateways N1,N2 [options]

Declare a virtual app, or replace its declaration

Options:
  --anchors string        nodes that may carry the traffic, comma separated
  --egress string         external addresses or domains the clients may reach, comma separated
  --gateways string       nodes that accept connections, comma separated (at least one)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the virtual apps are still at this revision
  --network network       the tenant's network the clients reach
  --pool range            the clients' address range (IPv4, /16 to /29, such as 10.8.0.0/24)
  --users string          accounts that may connect, comma separated
```

## sfcli vpn app delete

```text
Usage: sfcli vpn app delete APP [options]

Delete a virtual app (its reserved addresses must be released first)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the virtual apps are still at this revision
```

## sfcli vpn app ls

```text
Usage: sfcli vpn app ls [options]

List the virtual apps (--tenant T for one tenant)
```

## sfcli vpn address

```text
Usage: sfcli vpn address COMMAND [options]

A VPN key gets one client address in each virtual app it connects to. The
address is reserved once and stays with the key until it is released, so a
client's configuration does not change when it reconnects. Releasing is
separate from revoking the key; "vpn key revoke" releases the key's addresses
in the tenant named by --tenant. An account that is taken off a virtual app
keeps its addresses (it cannot connect any more); release them to give the
addresses back.

Commands:
  reserve  Reserve a VPN key's address in a virtual app
  release  Give a VPN key's address in a virtual app back
  ls       List reserved client addresses (yours; every account's for a system administrator)

Run 'sfcli vpn address COMMAND --help' for more about a command.
```

## sfcli vpn address reserve

```text
Usage: sfcli vpn address reserve APP KEY [--account NAME] [options]

Reserve a VPN key's address in a virtual app

Options:
  --account user          another user's (system administrator)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the addresses are still at this revision
```

## sfcli vpn address release

```text
Usage: sfcli vpn address release APP KEY [--account NAME] [options]

Give a VPN key's address in a virtual app back

Options:
  --account user          another user's (system administrator)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the addresses are still at this revision
```

## sfcli vpn address ls

```text
Usage: sfcli vpn address ls [options]

List reserved client addresses (yours; every account's for a system administrator)
```

## sfcli vpn config

```text
Usage: sfcli vpn config APP KEY --tenant T [options]

One block per entrance (gateway node) that is ready: its operating public key, its announced
external address with the seat's UDP port as Endpoint, and the ranges the VPN reaches.
The private key never reaches the cluster: put it in at PrivateKey yourself.
An entrance that cannot be used yet is left out and the reason is printed after the blocks.
```

## sfcli vpn server-key

```text
Usage: sfcli vpn server-key COMMAND [options]

Show, create, recreate or destroy the key of the VPN daemon on a node (system administrator)

Commands:
  show      Show what the VPN daemon of a node reported: key, version and protocols
  create    Make the server key of a node's VPN daemon when it has none
  recreate  Replace the server key of a node's VPN daemon with a new one
  destroy   Remove the server key of a node's VPN daemon (the node serves no VPN until create)

Run 'sfcli vpn server-key COMMAND --help' for more about a command.
```

## sfcli vpn server-key show

```text
Usage: sfcli vpn server-key show NODE [options]

Show what the VPN daemon of a node reported: key, version and protocols
```

## sfcli vpn server-key create

```text
Usage: sfcli vpn server-key create NODE [--wait 90s] [options]

Asks sfvd to make a key when it holds none (after a destroy; a first start makes its own). Nothing changes when there is one.
The command is kept in the node's memory and ends when sfvd reports; if the node restarts meanwhile, run it again.

Options:
  --wait duration  how long to wait for sfvd's report (default 1m30s)
```

## sfcli vpn server-key recreate

```text
Usage: sfcli vpn server-key recreate NODE [--wait 90s] [options]

Asks sfvd to make a new key and serve with it at once. There is no overlap: every client of the entries on that node loses its session
at that moment and must download its settings again (`vpn config`). Says "done" only after sfvd reports the new key in use.
The command is kept in the node's memory and ends when sfvd reports; if the node restarts meanwhile, run it again.

Options:
  --wait duration  how long to wait for sfvd's report (default 1m30s)
```

## sfcli vpn server-key destroy

```text
Usage: sfcli vpn server-key destroy NODE [--wait 90s] [options]

Asks sfvd to remove its key and close every seat. Its clients are cut at once and the node serves nothing until `create` or `recreate`.
The command is kept in the node's memory and ends when sfvd reports; if the node restarts meanwhile, run it again.

Options:
  --wait duration  how long to wait for sfvd's report (default 1m30s)
```
