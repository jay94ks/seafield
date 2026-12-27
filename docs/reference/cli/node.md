<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli node

## sfcli node

```text
Usage: sfcli node COMMAND [options]

List and run the nodes of the cluster

Commands:
  list            List nodes
  show            Show one node (system administrator)
  ledger          Show how many logins the request ledger holds (system administrator)
  add             Register a new node so it can join (system administrator)
  invite          Print the signed invitation a registered node joins with
  promote         Make a joined node a voter (system administrator)
  demote          Make a voter a non-voter (system administrator)
  cordon          Stop placing new containers on a node (running ones stay)
  uncordon        Allow new containers on a node again
  pause           Stop a node's containers in order before a reboot (system administrator)
  resume          Start what node pause stopped
  drain           Move the containers off a node (system administrator)
  isolate         Take a node out of the cluster's work, keeping its data (system administrator)
  restore         Bring an isolated node back (system administrator)
  remove          Remove a node from the cluster (system administrator)
  cleanup         Let go of what a removed node left behind (system administrator)
  renew           Take over a stalled isolate, restore or remove with your own authority (system administrator)
  rotate-key      Give a node a new identity key (system administrator)
  set-endpoint    Change the address of a node that has joined (system administrator)
  diagnostics     Save a diagnostics bundle (tar.gz, no secrets) of a node
  inspect         Read one diagnostics topic of a node (status, refusals, events, journal, net, nft, conntrack, waits, container, problems)
  engine          Show a node's container engine (system administrator)
  engine-set      Change a node's engine settings in its node.yaml (system administrator)
  engine-restart  Restart a node's container engine (system administrator)
  logs            Print a cluster app's (or --container's) logs on a node (same as sfcli logs --node)
  disks           Show the disks of nodes
  firewall        Show or change a node's inbound firewall (system administrator)
  tenants         Show how much of a node each tenant uses (system administrator)
  shell           Open a shell on a node, or manage who may
  key             Ask for an SSH key on a node's root account, or see it
  images          List the container images cached on a node (system administrator)
  image-merge     Show or turn image blob merging on a node on or off (system administrator)
  storage         Manage the storage directories of nodes
  quota           Show or set what all tenants together may use on a node (system administrator)
  root            Show or change which tenants may run root containers on a node (system administrator)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli node COMMAND --help' for more about a command.
```

## sfcli node list

```text
Usage: sfcli node list [options]

Lists the nodes the current tenant may use. With --all, or when no
tenant is set, a system administrator sees every node with its membership
and lifecycle state.

Options:
  --all  every node in the cluster (system administrator); the default when no tenant is set
```

## sfcli node show

```text
Usage: sfcli node show NODE [options]

Show one node (system administrator)
```

## sfcli node ledger

```text
Usage: sfcli node ledger [options]

Every login that signs one change stays in the cluster's request ledger until
the ledger epoch rotates. At the limit no change of a new login is admitted.
```

## sfcli node add

```text
Usage: sfcli node add NODE [options]

Registers a node by name, address and public key. On the new node,
'sfcd identity show DIR' prints the key. Then export the invitation with
'sfcli node invite NODE' and run 'sfcd join --invitation FILE' there.
The node joins as a non-voter; 'sfcli node promote' makes it a voter.
A node that was added but never joined can be added again with
--replace (for example with a new key), or forgotten with 'sfcli node
remove NODE'.

Options:
  --endpoint host:port    host:port the cluster reaches the node at
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --public-key key        the node's public key (64 hex characters)
  --replace               cancel the invitation of a node with this name that never joined, then register it again
```

## sfcli node invite

```text
Usage: sfcli node invite NODE [options]

Prints the invitation for 'sfcd join --invitation FILE'. Register the node with 'sfcli node add' first.

Options:
  --out file  write to this new file instead of standard output
```

## sfcli node promote

```text
Usage: sfcli node promote NODE [options]

Make a joined node a voter (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node demote

```text
Usage: sfcli node demote NODE [options]

Make a voter a non-voter (system administrator)

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node cordon

```text
Usage: sfcli node cordon NODE [REASON] [options]

cordon keeps running containers where they are and only stops new ones
from being placed on the node. REASON is an optional one-line note (up to
256 characters) shown by 'sfcli node list --all' and 'sfcli node show'.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node uncordon

```text
Usage: sfcli node uncordon NODE [options]

cordon keeps running containers where they are and only stops new ones
from being placed on the node. REASON is an optional one-line note (up to
256 characters) shown by 'sfcli node list --all' and 'sfcli node show'.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node pause

```text
Usage: sfcli node pause NODE [options]

pause stops the containers of apps and standalone containers on the node,
those with a volume last. Nothing is moved to another node. They start again
after the node's next boot, at 'sfcli node resume', or 30 minutes after the
last stop when the node was not rebooted and --hold was not given.
Before a container stops it is taken off the gateways and its names, and its
requests are waited for. A deployment that needs this node waits until the
pause ends. The command follows the pause for at most 10 minutes; what is left
then is printed, and it exits 0.

Options:
  --hold                  stay paused until a reboot or node resume
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node resume

```text
Usage: sfcli node resume NODE [options]

pause stops the containers of apps and standalone containers on the node,
those with a volume last. Nothing is moved to another node. They start again
after the node's next boot, at 'sfcli node resume', or 30 minutes after the
last stop when the node was not rebooted and --hold was not given.
Before a container stops it is taken off the gateways and its names, and its
requests are waited for. A deployment that needs this node waits until the
pause ends. The command follows the pause for at most 10 minutes; what is left
then is printed, and it exits 0.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node drain

```text
Usage: sfcli node drain NODE [options]

Moves every movable container to other nodes and waits until they
run there. Cordon the node first so nothing new lands on it. Containers
that cannot move block the drain unless --leave-blocked.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --leave-blocked         move what can move and leave blocked containers
  --no-wait               return once the server accepts the change
```

## sfcli node isolate

```text
Usage: sfcli node isolate NODE [options]

Take a node out of the cluster's work, keeping its data (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node restore

```text
Usage: sfcli node restore NODE [options]

Bring an isolated node back (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node remove

```text
Usage: sfcli node remove NODE [options]

Removes a drained node. The node must hold no containers, volumes
or storage the cluster still needs. --force removes a node that is gone
for good; what it held is kept as stranded records, not deleted.
A node that was added but never joined is not removed but forgotten: its
invitation is cancelled and its name, key and endpoint are free again.

Options:
  --dry-run               only show what would change
  --force                 remove a node that cannot be reached
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node cleanup

```text
Usage: sfcli node cleanup NODE [options]

After 'node remove --force', the cluster keeps the removed node's records
because nobody saw them closed. cleanup lets the ones that block other
nodes go: its network members and their TUN and bridge sources. They are
recorded as abandoned, not closed. Records that follow the node name
(quotas, storage roots, placements) stay for a node of the same name, and
volume data is never deleted. --dry-run lists everything first.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node renew

```text
Usage: sfcli node renew NODE [options]

A node operation keeps running on the authority of the administrator who
started it. If that authority is gone (the account was disabled or lost
the role), the operation waits. renew lets you carry the same operation on
with your authority; it does not start a new one.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node rotate-key

```text
Usage: sfcli node rotate-key NODE [options]

Give a node a new identity key (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node set-endpoint

```text
Usage: sfcli node set-endpoint NODE HOST:PORT [options]

Records a joined node's new address after its IP or port changed, and
has the leader install it as the node's Raft address. Its vote, key and
containers stay. On the node, set node.yaml 'listen' to the same address
and run 'sfcd set-listen' with sfcd stopped, then start sfcd. For a node
that was added but never joined, use 'sfcli node add NODE --replace'.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node diagnostics

```text
Usage: sfcli node diagnostics NODE [options]

The bundle holds a config summary, the node status, the newest events and
Go pprof profiles: heap and goroutine always, CPU with --cpu-profile. A profile
that does not fit the 64KiB limit is left out (goroutine first, then heap) and
named in Omitted. Open them with go tool pprof.

--cpu-profile is at most 20s: the whole read must answer inside the 30s
handler deadline of the server. For a longer sample run it again (the newest
three CPU profiles also stay on the node, in its profiles directory) and open
them together: go tool pprof a.pb.gz b.pb.gz c.pb.gz merges them.

Options:
  --cpu-profile duration  also record a CPU profile of the node's sfcd for this duration (up to 20s; adds it to the request deadline)
  --dir directory         save the bundle and every inspect topic the node answers into this new directory (DIR/<topic>.json, DIR/index.json)
  --out file              write the bundle to this new file (default NODE-diagnostics.tar.gz)
```

## sfcli node inspect

```text
Usage: sfcli node inspect NODE TOPIC [--name APP] [options]

Reads what one node sees right now, for investigation. It needs the account's diagnostics-read grant for that node (sfcli diagnostics grant). Topics: status (build, features, clock, leader, Raft index, debug features), refusals (recent refused requests), events (recent event log rows), journal (resource journals: desired, applied and in-flight state, without settings), net (links, routes of every table, rules, neighbors, sysctls), nft (the nftables ruleset), conntrack (tracked connections and table stats), problems (event loop steps failing now: since when, how often, the error) and container (a cluster app's container, --name APP such as web: image, command, entrypoint, user, mounts, networks, ports, state, and environment names without values; a tenant app's container is read with sfcli app inspect); net, nft and conntrack need diagnostics.enabled in the node.yaml of that node.

Options:
  --after uint        refusals, journal: continue from the Next of an earlier read
  --container string  net: read this container's network namespace (its name or ID) instead of the node's
  --dst string        conntrack: original destination address or prefix
  --grep string       nft: only rules containing this text (a mark such as 0x5fc0e9e5 also matches as the kernel holds it)
  --mark string       conntrack: mark, 0xVALUE or 0xVALUE/0xMASK
  --name string       container: the cluster app (web, or its container name sfc-cluster-app-web)
  --proto string      conntrack: protocol (tcp, udp, icmp, ...)
  --src string        conntrack: original source address or prefix
  --table string      nft: only this table
  --zone int          conntrack: zone
```

## sfcli node engine

```text
Usage: sfcli node engine NODE [--disk] [options]

Reads the engine of one node now: name and versions, node.yaml settings against the ones it started with, the event feed, and each running container's OOM kills and pressure. --disk also measures the engine's data directory, which reads all of it.

Options:
  --disk  also measure the size of the engine's data directory
```

## sfcli node engine-set

```text
Usage: sfcli node engine-set NODE [--build on|off] [--quiet D] [--wait D] [--size N] [options]

Writes engine.build and engine.logs of one node's node.yaml; other lines and comments stay. The engine uses them after `sfcli node engine-restart`, and log settings reach containers made after that.

Options:
  --build string  image builds on this server: on or off
  --quiet string  engine.logs.quiet, such as 500ms
  --size string   engine.logs.size, such as 64MiB
  --wait string   engine.logs.wait, such as 5s
```

## sfcli node engine-restart

```text
Usage: sfcli node engine-restart NODE [options]

Restarts sfed on one node and waits until it answers. Containers keep running; image builds and exec sessions under way are ended.
```

## sfcli node logs

```text
Usage: sfcli node logs NODE [NAME] [options]

Same as sfcli logs --node NODE NAME. --container reads any stored container log on that node instead. --sfcd
reads that node's own sfcd log (needs its diagnostics-read grant).

Options:
  --container CONTAINER  any stored CONTAINER (name or ID) instead of NAME
  --cursor CURSOR        continue from this CURSOR
  -f                     follow new lines
  --level LEVEL          lowest LEVEL: debug, info, warn or error (with --sfcd; default info)
  --max-bytes N          print at most N bytes
  --sfcd                 the node's own sfcd log (with --node)
  --since time           from this RFC3339 time
  --stderr               only standard error
  --stdout               only standard output
  --sub NAME[,NAME]      only these features, NAME[,NAME] (with --sfcd); repeat for more
  --tail N               last N lines (at most 10000)
  --timestamps           show timestamps
  --until time           up to this RFC3339 time
```

## sfcli node disks

```text
Usage: sfcli node disks [NODE] [options]

Shows the disks of the nodes the tenant may use, with --all every disk (system administrator).

Options:
  --all  every node, not only the tenant's (system administrator)
```

## sfcli node firewall

```text
Usage: sfcli node firewall COMMAND [options]

Show or change a node's inbound firewall (system administrator)

Commands:
  show    Show a node's firewall rules, locked rules and the node's other input rules (nft expressions)
  allow   Let traffic in
  deny    Drop traffic (deny rules are checked before allow rules)
  update  Change one rule; fields not given stay as they are
  remove  Remove rules by ID
  policy  Set what happens to traffic no rule matches: follow the cluster (inherit), return to the node's own INPUT rules, or drop
  log     Show earlier firewall changes on a node, newest first

Run 'sfcli node firewall COMMAND --help' for more about a command.
```

## sfcli node firewall show

```text
Usage: sfcli node firewall show NODE [options]

Show a node's firewall rules, locked rules and the node's other input rules (nft expressions)
```

## sfcli node firewall allow

```text
Usage: sfcli node firewall allow NODE tcp/PORT|udp/PORT|icmp|any [--from PREFIX]... [options]

Let traffic in

Options:
  --comment string  a short note
  --from prefix     source prefix such as 203.0.113.0/24; repeat for more (default: anywhere)
  --id ID           operation ID (default: a new one)
```

## sfcli node firewall deny

```text
Usage: sfcli node firewall deny NODE tcp/PORT|udp/PORT|icmp|any [--from PREFIX]... [options]

Drop traffic (deny rules are checked before allow rules)

Options:
  --comment string  a short note
  --from prefix     source prefix such as 203.0.113.0/24; repeat for more (default: anywhere)
  --id ID           operation ID (default: a new one)
```

## sfcli node firewall update

```text
Usage: sfcli node firewall update NODE RULE [--action allow|deny] [--match tcp/PORT|...] [--from PREFIX]... [--from-anywhere] [--comment TEXT] [options]

Change one rule; fields not given stay as they are

Options:
  --action string   allow or deny
  --comment string  a short note (empty with --comment '' clears it)
  --from prefix     source prefix; replaces the rule's sources; repeat for more
  --from-anywhere   match every source
  --id ID           operation ID (default: a new one)
  --match string    tcp/PORT, udp/PORT, a range, icmp or any
```

## sfcli node firewall remove

```text
Usage: sfcli node firewall remove NODE RULE... [options]

Remove rules by ID

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli node firewall policy

```text
Usage: sfcli node firewall policy NODE inherit|return|drop [options]

Set what happens to traffic no rule matches: follow the cluster (inherit), return to the node's own INPUT rules, or drop

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli node firewall log

```text
Usage: sfcli node firewall log NODE [--before REVISION] [options]

Show earlier firewall changes on a node, newest first

Options:
  --before revision  only changes before this revision
```

## sfcli node tenants

```text
Usage: sfcli node tenants NODE [options]

Show how much of a node each tenant uses (system administrator)
```

## sfcli node shell

```text
Usage: sfcli node shell NODE [options]

Opens an interactive shell on NODE as the node's shell account. The
session is recorded on the node; losing the connection closes it and
never opens another one.

Commands:
  policy    Show or change the shell policy (system administrator)
  grant     Set the nodes a user may open shells on (system administrator)
  sessions  List shell sessions
  close     Close an open shell session

Run 'sfcli node shell COMMAND --help' for more about a command.
```

## sfcli node shell policy

```text
Usage: sfcli node shell policy [NODE] [options]

Without options, shows the cluster shell policy, each node's setting
and the grants. --enable/--disable, --max-sessions and --idle change the
cluster default. With NODE, --shell on|off|inherit (and --sudo) set that
node.

Options:
  --disable               refuse shells by default
  --enable                allow shells by default
  --id id                 operation id to use instead of a new one
  --idle duration         close a shell after this long without input (1m..24h)
  --if-revision revision  change only if the record is still at this revision
  --max-sessions int      sessions per user per node (1..16)
  --shell string          with NODE: on, off or inherit
  --sudo                  with NODE and --shell on: allow sudo
```

## sfcli node shell grant

```text
Usage: sfcli node shell grant USER [NODE...] [options]

Replaces the user's grant with exactly the listed nodes. --revoke removes the grant.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --revoke                remove the user's grant
```

## sfcli node shell sessions

```text
Usage: sfcli node shell sessions [options]

List shell sessions

Options:
  --node node   only sessions on this node
  --state open  only open or closed sessions
```

## sfcli node shell close

```text
Usage: sfcli node shell close SESSION [options]

Close an open shell session

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node key

```text
Usage: sfcli node key COMMAND [options]

A node key is one public key the node puts in root's authorized_keys
under the name seafield-node-key. It needs the node's shell to be allowed
(sfcli node shell policy) and a system administrator's approval
(sfcli approval approve node-key/NODE/ID). It lives 7 days from the request
or the last extension; the node removes it then, or at once when it is
revoked, denied or the node's shell is turned off.

Commands:
  request  Ask for a public key on NODE (waits for approval)
  extend   Ask to extend NODE's approved key; a system administrator decides, then 7 days from the decision (its requester)
  revoke   Remove NODE's key now (its requester or a system administrator)
  status   Ask NODE whether it holds its node key now

Run 'sfcli node key COMMAND --help' for more about a command.
```

## sfcli node key request

```text
Usage: sfcli node key request NODE [options]

Ask for a public key on NODE (waits for approval)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --public-key file       file with one OpenSSH public key (- for stdin)
```

## sfcli node key extend

```text
Usage: sfcli node key extend NODE ID [options]

Ask to extend NODE's approved key; a system administrator decides, then 7 days from the decision (its requester)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node key revoke

```text
Usage: sfcli node key revoke NODE ID [options]

Remove NODE's key now (its requester or a system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node key status

```text
Usage: sfcli node key status NODE [options]

Ask NODE whether it holds its node key now
```

## sfcli node images

```text
Usage: sfcli node images NODE [options]

Lists the images on NODE with the containers and deployments that still use them.

Commands:
  delete  Delete unused cached images from a node (system administrator)

Run 'sfcli node images COMMAND --help' for more about a command.
```

## sfcli node images delete

```text
Usage: sfcli node images delete NODE ID... [options]

Deletes 1 to 8 images by their full sha256 ID. An image any container or deployment still uses is refused.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli node image-merge

```text
Usage: sfcli node image-merge COMMAND [options]

Show or turn image blob merging on a node on or off (system administrator)

Commands:
  list     List every node and whether it merges image blobs
  set      Turn image blob merging on a node on or off
  blobs    List the image blobs a node keeps once for several registries
  discard  Discard shared blobs no registry refers to, without the 7-day wait (system administrator)

Run 'sfcli node image-merge COMMAND --help' for more about a command.
```

## sfcli node image-merge list

```text
Usage: sfcli node image-merge list [options]

List every node and whether it merges image blobs
```

## sfcli node image-merge set

```text
Usage: sfcli node image-merge set NODE on|off [options]

on makes the node merge identical image blobs into the cluster image
store from now on. off stops new merging; blobs already merged stay and are
still served.

Options:
  --id value           operation ID (default: a new one)
  --if-revision value  apply only if the image-merge book is still at this revision
```

## sfcli node image-merge blobs

```text
Usage: sfcli node image-merge blobs NODE [options]

Shows each shared blob's digest, size and how many registries refer to it;
which tenant or repository refers to it is not shown. A blob no registry
refers to is discarded 7 days later ('discard --now' does it at once).
```

## sfcli node image-merge discard

```text
Usage: sfcli node image-merge discard NODE [DIGEST...] --now [options]

A shared blob no registry refers to is discarded 7 days after its last
reference went. discard --now removes them at once: the listed digests, or
every one waiting when none is given. A blob a registry still refers to is
never removed.

Options:
  --now  discard now instead of waiting 7 days
```

## sfcli node storage

```text
Usage: sfcli node storage COMMAND [options]

A storage directory is an existing directory on a node that volumes
and registries may be placed in. sfcli never formats, mounts, creates or
deletes the directory itself.

Commands:
  list             List storage directories
  show             Show one storage directory (system administrator)
  space            Show free space per filesystem (system administrator)
  add              Register an existing directory as storage (system administrator)
  set              Change who may use a storage directory and how much (system administrator)
  archive-default  Make a storage directory the node's default Volume archive location (system administrator)
  drain            Stop placing new volumes in a storage directory (system administrator)
  remove           Forget a drained, empty storage directory (system administrator)

Run 'sfcli node storage COMMAND --help' for more about a command.
```

## sfcli node storage list

```text
Usage: sfcli node storage list [NODE] [options]

Lists the directories the tenant may use, with --all every directory (system administrator).

Options:
  --all  every directory with its settings (system administrator)
```

## sfcli node storage show

```text
Usage: sfcli node storage show NODE NAME [options]

Show one storage directory (system administrator)
```

## sfcli node storage space

```text
Usage: sfcli node storage space [NODE] [options]

Asks each node for the space of its storage directories now and adds them up per filesystem. It is an observation, not a reservation.
```

## sfcli node storage add

```text
Usage: sfcli node storage add NODE NAME [options]

Register an existing directory as storage (system administrator)

Options:
  --all-tenants           let every tenant use it (instead of --tenants)
  --allow-system-disk     register a directory on the system disk (not a separately mounted disk) without asking
  --capacity string       most bytes its fixed volumes may reserve, or unlimited (default unlimited)
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --path directory        existing absolute directory on the node
  --tenants string        tenants that may use it, comma separated (default none)
```

## sfcli node storage set

```text
Usage: sfcli node storage set NODE NAME [options]

Sends only what changes: the tenants to add or remove, whether every
tenant may use it (--all-tenants=true|false), and the capacity limit when
--capacity is given. Adding a tenant that is already allowed, removing one
that is not, or editing the list while every tenant is allowed is refused.
--all-tenants=false starts a new list from --add-tenants. A capacity below
what its fixed volumes already reserve is refused.

Options:
  --add-tenants string     tenants to allow, comma separated
  --all-tenants            let every tenant use it (true) or only the listed ones (false); default unchanged
  --capacity string        most bytes its fixed volumes may reserve, or unlimited (default unchanged)
  --id id                  operation id to use instead of a new one
  --if-revision revision   change only if the record is still at this revision
  --remove-tenants string  tenants to take away, comma separated
```

## sfcli node storage archive-default

```text
Usage: sfcli node storage archive-default NODE NAME [options]

Archived Volumes of a taken-down app go to this directory unless the
archive names another one. A node has at most one default; making a new
one replaces the old. --clear stops NAME being the default. Without a
default, an archive stays in the directory the Volume is in. A draining
directory cannot be the default, and draining one clears it.

Options:
  --clear                 stop NAME being the default
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node storage drain

```text
Usage: sfcli node storage drain NODE NAME [options]

Stop placing new volumes in a storage directory (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node storage remove

```text
Usage: sfcli node storage remove NODE NAME [options]

Forget a drained, empty storage directory (system administrator)

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli node quota

```text
Usage: sfcli node quota COMMAND [options]

Show or set what all tenants together may use on a node (system administrator)

Commands:
  show  Show a node's node-wide limit
  set   Set a node's node-wide limit (system administrator)

Run 'sfcli node quota COMMAND --help' for more about a command.
```

## sfcli node quota show

```text
Usage: sfcli node quota show NODE [options]

Show a node's node-wide limit
```

## sfcli node quota set

```text
Usage: sfcli node quota set NODE --cpu N --memory SIZE [--swap SIZE] [limits] [options]

Set a node's node-wide limit (system administrator)

Options:
  --consumers int            containers that may join a managed network or DNS
  --cpu float                CPU cores (decimals allowed)
  --id ID                    operation ID (default: a new one)
  --if-revision revision     change only if the limit is still at this revision (0: new)
  --ingress-buffer size      ingress buffer size (default 0B)
  --ingress-connections int  ingress connections at a time
  --ingress-instances int    ingress instances
  --ingress-listeners int    ingress listeners
  --ingress-requests int     ingress requests at a time
  --memory size              memory (RAM) size, such as 16GiB (default 0B)
  --networks uint            managed networks on the node
  --packet-queue int         packets queued per TUN network (0 with --packet-queue-bytes 0: none)
  --packet-queue-bytes size  size queued per TUN network (default 0B)
  --swap size                swap size workloads may use on top of --memory (default 0) (default 0B)
```

## sfcli node root

```text
Usage: sfcli node root COMMAND [options]

Show or change which tenants may run root containers on a node (system administrator)

Commands:
  list    List nodes and the tenants granted root containers there
  allow   Let tenants run root containers on a node (its node.yaml containers.root must list them too)
  revoke  Stop tenants running root containers on a node; their running root containers stop now

Run 'sfcli node root COMMAND --help' for more about a command.
```

## sfcli node root list

```text
Usage: sfcli node root list [options]

List nodes and the tenants granted root containers there
```

## sfcli node root allow

```text
Usage: sfcli node root allow NODE TENANT... [options]

Let tenants run root containers on a node (its node.yaml containers.root must list them too)

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli node root revoke

```text
Usage: sfcli node root revoke NODE TENANT... [options]

Stop tenants running root containers on a node; their running root containers stop now

Options:
  --id ID  operation ID (default: a new one)
```
