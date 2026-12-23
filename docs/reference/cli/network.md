<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli network

## sfcli network

```text
Usage: sfcli network COMMAND [options]

Manage a tenant's networks (network.yaml)

Commands:
  list            List the tenant's networks
  show            Show a network's nodes, addresses, DNS and any change in progress
  create          Create a network from network.yaml (- reads standard input)
  update          Change a network to match network.yaml
  delete          Delete a network once no container uses it
  users           List the apps and containers that use a network
  system          Show the system network for cluster apps
  bridge          Link two whole networks with a virtual bridge
  transit-permit  Let a node relay SFCP sessions between members that cannot reach each other
  transit         Set whether a network's user packets may use a relay (off, auto, or only the listed exits)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli network COMMAND --help' for more about a command.
```

## sfcli network list

```text
Usage: sfcli network list [options]

List the tenant's networks

Options:
  --all  every tenant's networks (system administrator)
```

## sfcli network show

```text
Usage: sfcli network show NETWORK [options]

Show a network's nodes, addresses, DNS and any change in progress
```

## sfcli network create

```text
Usage: sfcli network create -f network.yaml [options]

Create a network from network.yaml (- reads standard input)

Options:
  -f file  network file
  --id ID  operation ID (default: a new one)
```

## sfcli network update

```text
Usage: sfcli network update -f network.yaml [options]

Change a network to match the file. A DNS change applies at once.
Changing addresses or nodes takes the network out of use: each node
stops new use of it, waits until no container uses it any more, and then
the new network is applied. Stop the apps on the network first; the command
waits for them and says what it is waiting for. With --no-wait, or when
interrupted, continue with 'sfcli op resume ID'.

Options:
  -f file    network file
  --id ID    operation ID (default: a new one)
  --no-wait  do the steps that need no waiting and return
```

## sfcli network delete

```text
Usage: sfcli network delete NETWORK [options]

Delete a network. DNS is turned off first, then new use stops on every
node; each node leaves on its own once no container uses the network
there, and the last one removes it. Stop the apps on it first. Once new use
has stopped everywhere the delete finishes on the cluster even if this
command stops; with --no-wait, or when interrupted earlier, continue with
'sfcli op resume ID'.

Options:
  --id ID    operation ID (default: a new one)
  --no-wait  do the steps that need no waiting and return
```

## sfcli network users

```text
Usage: sfcli network users NETWORK [options]

List the apps and containers that use a network
```

## sfcli network system

```text
Usage: sfcli network system COMMAND [options]

Show the system network for cluster apps

Commands:
  show  Show the system network: its range, the nodes using it and its members

Run 'sfcli network system COMMAND --help' for more about a command.
```

## sfcli network system show

```text
Usage: sfcli network system show [options]

Show the system network sfc-system. sfcd makes it when a node
turns on a cluster app (node.yaml cluster_apps), joins every work node to it, and
removes it once no node uses it. Users are the nodes that run cluster apps.
Its range is fixed: each node's own address (its tunnel address in every
network) comes from the node addresses block, and the pools from before it.
Reading it needs the system administrator.
```

## sfcli network bridge

```text
Usage: sfcli network bridge COMMAND [options]

Link two whole networks with a virtual bridge

Commands:
  list     List the bridges with one of the tenant's networks as a side
  create   Bridge one of your networks to another network
  approve  Approve another tenant's bridge to your network
  close    Close a bridge from either side

Run 'sfcli network bridge COMMAND --help' for more about a command.
```

## sfcli network bridge list

```text
Usage: sfcli network bridge list [options]

List the bridges with one of the tenant's networks as a side
```

## sfcli network bridge create

```text
Usage: sfcli network bridge create NAME --network NET --to [TENANT/]NET [options]

Create a virtual bridge named NAME between your network --network and
--to: every member node of one reaches every member node of the other.
Two networks of your tenant are linked at once. Another tenant's network
must take bridges (its bridge-inbound option), and its manager approves
with 'sfcli network bridge approve'. Two networks whose addresses overlap
are never linked; domain names are not shared.

--direction both (default), out (only your network starts connections) or
in (only the other network does). --protocol tcp|udp with --ports narrows
it; without them every protocol and port passes.

Options:
  --direction both       both, out or in (default both)
  --id ID                operation ID (default: a new one)
  --network network      your network
  --ports PORTS          PORTS like 80 or 8000-8100, separated by commas (needs --protocol)
  --protocol string      tcp or udp (default: every protocol)
  --to [TENANT/]NETWORK  the other [TENANT/]NETWORK (default tenant: yours)
```

## sfcli network bridge approve

```text
Usage: sfcli network bridge approve OWNER/NAME [options]

Approve another tenant's bridge to your network

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the bridge is still at this revision
```

## sfcli network bridge close

```text
Usage: sfcli network bridge close [OWNER/]NAME [options]

Close a bridge from either side

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the bridge is still at this revision
```

## sfcli network transit-permit

```text
Usage: sfcli network transit-permit COMMAND [options]

A relay carries the sessions of every pair among the members in its permit,
and nothing else; it cannot read them. Both ends of a pair check the permit
too, so a permit widens nothing on its own. A node that is removed from the
cluster simply stops counting. Revoking a permit closes the transit sessions
it allowed.

Commands:
  grant   Let RELAY carry traffic between the MEMBERs under a bandwidth cap (replaces its permit)
  revoke  Take a relay's permit back (its transit sessions close)
  ls      List the relays and the members each carries between

Run 'sfcli network transit-permit COMMAND --help' for more about a command.
```

## sfcli network transit-permit grant

```text
Usage: sfcli network transit-permit grant RELAY MEMBER MEMBER... [options]

Let RELAY carry traffic between the MEMBERs under a bandwidth cap (replaces its permit)

Options:
  --control               carry SFCP sessions between the members (control traffic)
  --flows N               lower the relay's flow table to N flows (default: the node's own 65536)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the transit permits are still at this revision
  --network TENANT/NAME   carry the user packets of the network TENANT/NAME (repeatable)
  --rate string           required: the most the relay carries under this permit, all sessions together, such as 10Mbit, 500Kbit, 2Gbit or 1MB (bytes per second)
```

## sfcli network transit-permit revoke

```text
Usage: sfcli network transit-permit revoke RELAY [options]

Take a relay's permit back (its transit sessions close)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the transit permits are still at this revision
```

## sfcli network transit-permit ls

```text
Usage: sfcli network transit-permit ls [options]

List the relays and the members each carries between
```

## sfcli network transit

```text
Usage: sfcli network transit NETWORK off|auto|exit [EXIT-NODE...] [options]

off: no relay for this network (the default).
auto: any relay whose permit names the network.
exit: only the listed exit nodes, the first live one in the order given; when
all of them are down the network is closed to relayed traffic, and nothing
falls back to another path.

The setting is the network's, the same on every member. It widens nothing:
a relay still needs an administrator's permit that names the network, and
until the relay path for user packets is in this build, a network's user
packets are not carried through a relay whatever is set.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the networks are still at this revision
```
