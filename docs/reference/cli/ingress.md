<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli ingress

## sfcli ingress

```text
Usage: sfcli ingress COMMAND [options]

Ingress routes are declared in app.yaml. These commands show what each
node actually serves, block traffic for a while, and change the gateway
listeners, load balancing and drains on top of the app's routes.

Commands:
  list         List ingresses and their state on each node
  show         Show one ingress: routes, backends, listeners and certificates
  metrics      Show the last 60 seconds of request metrics of one ingress
  errors       Show recent failed requests of one ingress
  limits       Show the limits in force on each route of one ingress
  health       List the backends an ingress holds down, or check them now
  history      Show recent gateway and drain changes
  blocks       List blocks and where they are applied
  block        Block traffic to an ingress target for a while
  unblock      Remove a block
  extend       Keep a block that expires for longer
  gateways     Show or set a node's shared gateway listeners (system administrators)
  drain        Stop sending new requests to an app (on one node or everywhere)
  undrain      Send requests to a drained app again
  tree         Show the ingress tree: domains, hosts, paths and their slots
  slot         Add, change, remove, enable or disable ingress slots
  error        Answer failed or stopped requests with a page or another service
  maintenance  Answer all of an app's addresses with a notice app or page
  domain       Add or remove domains of the ingress tree (system administrators)
  port         Set the ports a host answers on and whether they are secured
  alias        Set the extra names a host answers on
  cert         Pick the certificates a host presents
  placement    Choose the ingress nodes and gateways that serve a host or path
  registry     Place a registry in the ingress tree (docker login, push, pull)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli ingress COMMAND --help' for more about a command.
```

## sfcli ingress list

```text
Usage: sfcli ingress list [options]

List ingresses and their state on each node

Options:
  --all        every tenant you can read (system administrators: the whole cluster)
  --app app    only this app
  --node node  only this node
```

## sfcli ingress show

```text
Usage: sfcli ingress show KEY [options]

Show one ingress: routes, backends, listeners and certificates. KEY is a key from 'sfcli ingress list'.
```

## sfcli ingress metrics

```text
Usage: sfcli ingress metrics KEY [options]

Show the last 60 seconds of request metrics of one ingress. KEY is a key from 'sfcli ingress list'.
```

## sfcli ingress errors

```text
Usage: sfcli ingress errors KEY [options]

Show recent failed requests of one ingress. KEY is a key from 'sfcli ingress list'.
```

## sfcli ingress limits

```text
Usage: sfcli ingress limits KEY [options]

Show the limits in force on each route of one ingress, as the node serving it applies them. KEY is a key from 'sfcli ingress list'.
```

## sfcli ingress health

```text
Usage: sfcli ingress health COMMAND [options]

A backend the ingress found down answers 503 until its recheck (3 minutes
unless the route says otherwise). 'health list' shows what each node holds
down and when its recheck is; 'health check' cancels those waits and
checks them at the next round, which is what to run after the cause (a
restarted server, a path that came back) is gone.

Commands:
  list   List the backends each node holds down
  check  Check the backends that are down now, without waiting for their recheck

Run 'sfcli ingress health COMMAND --help' for more about a command.
```

## sfcli ingress health list

```text
Usage: sfcli ingress health list [options]

List the backends each node holds down. Without --node every node the tenant may use is asked; a system
administrator sees every tenant's backends, a tenant user the tenant's own
(a check needs the right to manage the tenant's routes).

Options:
  --node node  only this node (default: every node)
```

## sfcli ingress health check

```text
Usage: sfcli ingress health check [options]

Check the backends that are down now, without waiting for their recheck. Without --node every node the tenant may use is asked; a system
administrator sees every tenant's backends, a tenant user the tenant's own
(a check needs the right to manage the tenant's routes).

Options:
  --node node  only this node (default: every node)
```

## sfcli ingress history

```text
Usage: sfcli ingress history [options]

Show recent gateway and drain changes

Options:
  --all        every tenant you can read (system administrators: the whole cluster)
  --app app    only this app
  --node node  only this node
```

## sfcli ingress blocks

```text
Usage: sfcli ingress blocks [options]

List blocks and where they are applied

Options:
  --all        every tenant you can read (system administrators: the whole cluster)
  --app app    only this app
  --node node  only this node
```

## sfcli ingress block

```text
Usage: sfcli ingress block ID [options]

Creates block ID. --scope chooses what is blocked:
  route     --app --key --route --host --prefix   one route of an ingress
  host      --host                                 every route of a host
  backend   --app --key --service --backend       take one backend out
  instance  --app --key                           a whole ingress
  source    --source CIDR [--apps a,b]            clients from a network
  tenant                                          every ingress of the tenant
  node      --node                                (system administrators)
  gateway   --gateway external|local              (system administrators)
The reason (--reason) is shown with the block. A block ID is never reused.

Options:
  --app app          app of the ingress
  --apps apps        comma-separated apps a source block applies to
  --backend backend  backend ID
  --cut-existing     also cut requests that are already running
  --for duration     remove the block after this long, such as 2h (default: until unblocked)
  --gateway string   only on the external, local or both gateways
  --host host        host name
  --id ID            operation ID (default: a new one)
  --key key          ingress key from 'sfcli ingress list'
  --node node        node
  --prefix prefix    path prefix of the route
  --response string  answer blocked requests with 503, 403 or reset (default 503)
  --route ID         route ID
  --scope string     what to block: route, host, backend, instance, source, tenant, node or gateway
  --service service  service of the backend
  --source CIDR      client network CIDR
```

## sfcli ingress unblock

```text
Usage: sfcli ingress unblock ID [options]

Remove a block

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the block is still at this revision
```

## sfcli ingress extend

```text
Usage: sfcli ingress extend ID [options]

Keep a block that expires for longer

Options:
  --for duration          new lifetime from now, such as 2h
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the block is still at this revision
```

## sfcli ingress gateways

```text
Usage: sfcli ingress gateways COMMAND [options]

Show or set a node's shared gateway listeners (system administrators)

Commands:
  show  Show the node's gateway settings and whether they are applied
  set   Replace the node's gateway settings from gateways.yaml

Run 'sfcli ingress gateways COMMAND --help' for more about a command.
```

## sfcli ingress gateways show

```text
Usage: sfcli ingress gateways show NODE [options]

Show the node's gateway settings and whether they are applied
```

## sfcli ingress gateways set

```text
Usage: sfcli ingress gateways set NODE [options]

Replaces the external and/or local gateway of NODE with gateways.yaml
(the format 'sfcli ingress gateways show NODE' prints). A gateway left out
of the file keeps its settings. Addresses must be real addresses of NODE.

Options:
  -f file                 gateways.yaml file
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the settings are still at this revision
```

## sfcli ingress drain

```text
Usage: sfcli ingress drain APP [options]

Stop sending new requests to an app (on one node or everywhere)

Options:
  --grace duration        let running requests finish for this long (at most 1h) (default 30s)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the drain record is still at this revision
  --node node             only on this node (default: every node of the app)
```

## sfcli ingress undrain

```text
Usage: sfcli ingress undrain APP [options]

Send requests to a drained app again

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the drain record is still at this revision
  --node node             only on this node (default: every node of the app)
```

## sfcli ingress tree

```text
Usage: sfcli ingress tree [ADDR] [options]

Shows the tenant's ingress tree (--cluster: the cluster's, system
administrators). Each slot line has its address, kind, state, who built it
(auto: an app.yaml) and its entries; ADDR shows only that address and
what is under it. --unpermitted lists only the slots that lost their
domain permit (the cluster stops serving them): address, owner and why.
Reading it changes nothing, so it can be run before an upgrade that starts
enforcing the permit to see which slots would stop. The server judges it
with the whole tree; from a server that does not say, only --cluster can be
listed (a tenant's own tree leaves out the points of other owners).

Options:
  --cluster      the cluster's tree (system administrators)
  --unpermitted  only the slots without a domain permit, with the reason (read-only)
```

## sfcli ingress slot

```text
Usage: sfcli ingress slot COMMAND [options]

Add, change, remove, enable or disable ingress slots

Commands:
  add      Add a slot at an address, or another entry to its slot
  set      Change a slot's limits, rotation, pattern order or recheck wait, or an entry's weight
  remove   Remove a slot, or one entry of it
  enable   Open a slot (or one entry of it) to traffic
  disable  Stop a slot's (or one entry's) traffic and keep it
  switch   Turn some entries of a slot off and others on in one change

Run 'sfcli ingress slot COMMAND --help' for more about a command.
```

## sfcli ingress slot add

```text
Usage: sfcli ingress slot add ADDR [options]

Adds a slot at ADDR (host[:port,port][/path]; the path may end in a
pattern such as /static/* or be * for the rest of a branch). A slot holds
one of:
  --target ...      load balancing over entries (add more with add again)
  --static STATUS   a fixed reply (--content-type, --body-file up to 64KiB)
  --redirect URL    a redirect (--status 301|302|307|308, --keep-query)
When a balance slot is already at ADDR, --target adds an entry to it.
Slots an app.yaml built change only through the app.yaml.

Options:
  --body-file file                     file with the static reply's body
  --cluster                            in the cluster's tree (system administrators)
  --content-type string                Content-Type of the static reply
  --health path                        health check path of the target
  --id ID                              operation ID (default: a new one)
  --if-revision revision               only if the tree of the scope is still at this revision
  --keep-query                         keep the query string on the redirect
  --network network                    the target's network (when its service has more than one)
  --off                                add the slot disabled
  --recheck seconds                    seconds before a down backend is checked again, 10 to 300 (default 180)
  --redirect URL                       redirect to this URL ({host}, {path} and {rest} are filled)
  --rotation KEY                       how the slot picks an entry: round-robin (default), weighted, least-request, hash:KEY, random or failover
  --static status                      reply with this HTTP status
  --status status                      redirect status: 301, 302 (default), 307 or 308
  --target KIND/NAME[/SERVICE][:PORT]  where requests go: KIND/NAME[/SERVICE][:PORT], such as app/shop/api:8080, standalone/landing:80, or cluster-app/web
  --weight weight                      entry weight for weighted rotation
```

## sfcli ingress slot set

```text
Usage: sfcli ingress slot set ADDR [options]

Changes one slot made by hand: --rotation (how it picks an entry),
--order (where a pattern slot is tried among its siblings; lower first),
--recheck (seconds before a down backend is checked again, 10 to 300;
0 restores the default 180),
the limits of a request (--request-timeout, --idle, --response, --body, --requests;
a value not given stays; a slot without limits needs --requests and takes
app.yaml's defaults for the rest; --requests above the listener's bound
makes the gateway ignore the slot's limits; --no-limits removes them; see
'sfcli ingress limits'),
or --entry E --weight W (E is the entry's target, such as app/shop/api:8080,
or its ID). Slots an app.yaml built change only through the app.yaml.

Options:
  --body string             the largest request body, such as 100MiB
  --cluster                 in the cluster's tree (system administrators)
  --entry entry             the entry whose weight changes
  --id ID                   operation ID (default: a new one)
  --idle long               end a request when nothing moves for this long
  --if-revision revision    only if the tree of the scope is still at this revision
  --no-limits               remove the slot's limits
  --order order             the pattern slot's order (default -1)
  --recheck seconds         seconds before a down backend is checked again, 10 to 300, or 0 for the default (180) (default -1)
  --request-timeout string  the longest a whole request may take, such as 24h
  --requests number         concurrent requests on this slot, up to the listener's number
  --response string         the longest wait for the backend's response header
  --rotation KEY            round-robin, weighted, least-request, hash:KEY, random or failover
  --slot ID                 the slot ID instead of ADDR
  --weight weight           the entry's new weight (default -1)
```

## sfcli ingress slot remove

```text
Usage: sfcli ingress slot remove ADDR [options]

Removes the slot at ADDR (made by hand) and stops its traffic; with
--entry E only that entry. To stop traffic but keep the slot, use
'sfcli ingress slot disable'.

Options:
  --cluster               in the cluster's tree (system administrators)
  --entry entry           only this entry (its target or ID)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --slot ID               the slot ID instead of ADDR
```

## sfcli ingress slot enable

```text
Usage: sfcli ingress slot enable ADDR [options]

Turns the slot at ADDR on or off by a voted change; with --entry E only
that entry. A disabled slot keeps its place and everything under it stops
(404 by default). Slots an app.yaml built can be turned on and off too.

Options:
  --cluster               in the cluster's tree (system administrators)
  --entry entry           only this entry (its target or ID)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the slot is still at this revision
  --slot ID               the slot ID instead of ADDR
```

## sfcli ingress slot disable

```text
Usage: sfcli ingress slot disable ADDR [options]

Turns the slot at ADDR on or off by a voted change; with --entry E only
that entry. A disabled slot keeps its place and everything under it stops
(404 by default). Slots an app.yaml built can be turned on and off too.

Options:
  --cluster               in the cluster's tree (system administrators)
  --entry entry           only this entry (its target or ID)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the slot is still at this revision
  --slot ID               the slot ID instead of ADDR
```

## sfcli ingress slot switch

```text
Usage: sfcli ingress slot switch ADDR [options]

Moves a slot's traffic in one voted change, such as to a new app:
  sfcli ingress slot switch shop.example.com/api --off app/shop/api:8080 --on app/shop-next/api:8080
--off and --on take comma-separated entries (targets or IDs).

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the slot is still at this revision
  --off entries           comma-separated entries to turn off
  --on entries            comma-separated entries to turn on
  --slot ID               the slot ID instead of ADDR
```

## sfcli ingress error

```text
Usage: sfcli ingress error COMMAND [options]

Answer failed or stopped requests with a page or another service

Commands:
  set      Send requests that fail at an address to a page or another service
  clear    Remove the error rules of an address
  list     List error rules (ADDR: those of its host)
  stopped  Set the status of requests to a disabled or held address
  minimal  Replace an app's 4xx and 5xx bodies with the cluster's error page

Run 'sfcli ingress error COMMAND --help' for more about a command.
```

## sfcli ingress error set

```text
Usage: sfcli ingress error set ADDR [options]

Sets the error rule of ADDR (a host, host:port or host/path), also
where an app.yaml built the slot; a deploy keeps it. --match lists the
ingress failures and upstream statuses it takes over: disabled, no-target,
upstream-dial, timeout, limit, upstream, 403, 5xx, 500-504. The request is
then answered by --static STATUS (--content-type, --body-file up to 64KiB),
by --to KIND/NAME[/SERVICE][:PORT], or by --to @seafield. Running set again
replaces the rule it set before. A rule nearer the request is tried first.

A maintenance page:
  sfcli ingress error set shop.example.com --match disabled --static 503 --body-file notice.html
  sfcli ingress slot disable shop.example.com/    # on
  sfcli ingress slot enable shop.example.com/     # off

Options:
  --body-file file              file with the static reply's body
  --cluster                     in the cluster's tree (system administrators)
  --content-type string         Content-Type of the static reply
  --health path                 health check path of the target
  --id ID                       operation ID (default: a new one)
  --if-revision revision        only if the tree of the scope is still at this revision
  --match failures or statuses  comma-separated failures or statuses
  --network network             the target's network (when its service has more than one)
  --static status               answer with this HTTP status
  --to target                   the target that answers, such as app/shop-notice/notice:8080
```

## sfcli ingress error clear

```text
Usage: sfcli ingress error clear ADDR [options]

Remove the error rules of an address

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress error list

```text
Usage: sfcli ingress error list [ADDR] [options]

List error rules (ADDR: those of its host)

Options:
  --cluster  the cluster's tree (system administrators)
```

## sfcli ingress error stopped

```text
Usage: sfcli ingress error stopped ADDR [options]

Sets what ADDR answers while a slot under it is disabled (--voted,
default 404) or held by the cluster (--hold, default 503). Without either
option both go back to the defaults.

Options:
  --cluster               in the cluster's tree (system administrators)
  --hold status           status while held
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --voted status          status while disabled
```

## sfcli ingress error minimal

```text
Usage: sfcli ingress error minimal HOST[:PORT] [options]

Replace an app's 4xx and 5xx bodies with the cluster's error page

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --off                   show the app's own bodies again
```

## sfcli ingress maintenance

```text
Usage: sfcli ingress maintenance COMMAND [options]

Answer all of an app's addresses with a notice app or page

Commands:
  on    Stand a notice app or page in for all of an app's addresses
  off   Take an app out of maintenance
  list  List the apps in maintenance

Run 'sfcli ingress maintenance COMMAND --help' for more about a command.
```

## sfcli ingress maintenance on

```text
Usage: sfcli ingress maintenance on APP [options]

Every address APP's app.yaml built is answered by --to app/NAME/SERVICE:PORT
(an app of the same tenant with an ingress line on each node that serves APP,
such as one with gateway: none) or by --static STATUS (--content-type, --body-file up to
64KiB). While APP is down in maintenance, its addresses stay its own and
answer with the notice. Requests and SSE/WebSocket connections open on APP are ended within
seconds. A deploy of APP keeps the maintenance; "off" ends it.

  sfcli ingress maintenance on app/shop --to app/shop-notice/notice:8080
  sfcli ingress maintenance off app/shop

Options:
  --body-file file        file with the static reply's body
  --content-type string   Content-Type of the static reply
  --force                 turn on although the notice app has no healthy backend
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --static status         answer with this HTTP status
  --to app                the app that answers, such as app/shop-notice/notice:8080
```

## sfcli ingress maintenance off

```text
Usage: sfcli ingress maintenance off APP [options]

Take an app out of maintenance

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress maintenance list

```text
Usage: sfcli ingress maintenance list [options]

List the apps in maintenance
```

## sfcli ingress domain

```text
Usage: sfcli ingress domain COMMAND [options]

An app's x-sfc.ingress lines become slots of the ingress tree only under
a domain of the tree. 'add DOMAIN --owner TENANT' gives the domain to a
tenant (its apps use it right away); without --owner it is a cluster
domain, where a tenant asks for a host ('request') and a system
administrator approves or rejects it. 'assign' changes a domain's owner.
'sfcli ingress tree --cluster' lists the domains.

Commands:
  add      Add a domain to the ingress tree
  remove   Remove a domain from the ingress tree
  assign   Give a domain to a tenant, or make it a cluster domain
  request  Ask for a host under a cluster domain (tenant)
  approve  Approve a tenant's waiting host (system administrators)
  reject   Reject a tenant's waiting host; the request is dropped

Run 'sfcli ingress domain COMMAND --help' for more about a command.
```

## sfcli ingress domain add

```text
Usage: sfcli ingress domain add DOMAIN [options]

Add a domain to the ingress tree

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the cluster's tree is still at this revision
  --owner tenant          the tenant the domain belongs to (default: the cluster)
```

## sfcli ingress domain remove

```text
Usage: sfcli ingress domain remove DOMAIN [options]

Remove a domain from the ingress tree

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the cluster's tree is still at this revision
```

## sfcli ingress domain assign

```text
Usage: sfcli ingress domain assign DOMAIN (--owner TENANT | --cluster) [options]

Give a domain to a tenant, or make it a cluster domain

Options:
  --cluster               make it a cluster domain (no owner)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the cluster's tree is still at this revision
  --owner tenant          the tenant the domain now belongs to
```

## sfcli ingress domain request

```text
Usage: sfcli ingress domain request HOST [options]

Ask for a host under a cluster domain (tenant)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tenant's tree is still at this revision
```

## sfcli ingress domain approve

```text
Usage: sfcli ingress domain approve HOST [options]

Approve a tenant's waiting host (system administrators)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the cluster's tree is still at this revision
```

## sfcli ingress domain reject

```text
Usage: sfcli ingress domain reject HOST [options]

Reject a tenant's waiting host; the request is dropped

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the cluster's tree is still at this revision
```

## sfcli ingress port

```text
Usage: sfcli ingress port COMMAND [options]

Set the ports a host answers on and whether they are secured

Commands:
  set     Set a host's port group (secured, protocols, upgrade)
  remove  Remove a host's port group (and what is set on it)

Run 'sfcli ingress port COMMAND --help' for more about a command.
```

## sfcli ingress port set

```text
Usage: sfcli ingress port set HOST[:PORT[,PORT]] [options]

Sets the ports PORT of HOST in the tree (tree port-add). Only the flags
given change; the other ports of the group keep their settings. --secured
(or --secured=false) answers with TLS from the cluster's certificates (a
gateway needs a TLS listener on the port), --protocols limits them
(http/1.1, h2, h3), and --upgrade sends a plain port to the secured one.
The default group of a host is :80 + :443 (secured): HOST:80, HOST:443,
HOST:80,443 and a bare HOST all write it, so 'port set HOST:80 --upgrade'
turns on the HTTP to HTTPS redirect. Other ports are a group of their
own. A registry at host:5443 needs that port secured; 'sfcli ingress
registry set' does it in the same change.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --no-upgrade            never redirect a plain port
  --protocols list        comma-separated list of http/1.1, h2 and h3 (default: all)
  --secured               answer with TLS
  --upgrade               redirect a plain port to the secured port
```

## sfcli ingress port remove

```text
Usage: sfcli ingress port remove HOST[:PORT[,PORT]] [options]

Removes the port group HOST:PORT[,PORT] from the tree (tree port-remove):
its port settings, and the Routable, placement and error settings of that
host:port mappable. Slots under it stay where they are.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress alias

```text
Usage: sfcli ingress alias COMMAND [options]

Set the extra names a host answers on

Commands:
  add     Answer on NAME.HOST as on HOST
  remove  Stop answering on NAME.HOST
  list    Show the extra names of a host

Run 'sfcli ingress alias COMMAND --help' for more about a command.
```

## sfcli ingress alias add

```text
Usage: sfcli ingress alias add HOST NAME [options]

Answer on NAME.HOST as on HOST. NAME is one label in front of HOST, such as www.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress alias remove

```text
Usage: sfcli ingress alias remove HOST NAME [options]

Stop answering on NAME.HOST. NAME is one label in front of HOST, such as www.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress alias list

```text
Usage: sfcli ingress alias list HOST [options]

Show the extra names of a host

Options:
  --cluster  in the cluster's tree (system administrators)
```

## sfcli ingress cert

```text
Usage: sfcli ingress cert COMMAND [options]

Pick the certificates a host presents

Commands:
  set    Pin the certificates of a host
  show   Show a host's certificate list
  clear  Remove a host's certificate list

Run 'sfcli ingress cert COMMAND --help' for more about a command.
```

## sfcli ingress cert set

```text
Usage: sfcli ingress cert set HOST CERT... [options]

Replaces the host's certificate list with the CERT arguments, tried in
the order written: the first valid one that covers the requested name is
presented. CERT is id=FINGERPRINT (the whole one or at least 12 characters),
issuer=NAME,serial=N, or host=NAME[,ecdsa|rsa] (the certificate the store
binds to NAME, followed on renewal).

  sfcli ingress cert set example.com id=3f9c2ab17e40
  sfcli ingress cert set example.com host=example.com,ecdsa host=example.com,rsa

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress cert show

```text
Usage: sfcli ingress cert show HOST [options]

Show a host's certificate list

Options:
  --cluster  in the cluster's tree (system administrators)
```

## sfcli ingress cert clear

```text
Usage: sfcli ingress cert clear HOST [options]

Removes the host's certificate list; the host then takes the list of the nearest host above it.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress placement

```text
Usage: sfcli ingress placement COMMAND [options]

Choose the ingress nodes and gateways that serve a host or path

Commands:
  set    Serve ADDR only on these ingress nodes and gateways
  clear  Serve ADDR wherever its parent is served

Run 'sfcli ingress placement COMMAND --help' for more about a command.
```

## sfcli ingress placement set

```text
Usage: sfcli ingress placement set ADDR [options]

Serves ADDR (a host, HOST:PORT, or a path) only on the places --on
names: NODE:GATEWAY (vps1:external), NODE (both gateways of that node) or
:GATEWAY (that gateway on every node). Other ingress nodes do not answer
for it, and its TLS keys go only to these nodes. The backends stay where
they are. System administrators only.

Options:
  --cluster               in the cluster's tree
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --on places             comma-separated places: NODE:GATEWAY, NODE or :GATEWAY
```

## sfcli ingress placement clear

```text
Usage: sfcli ingress placement clear ADDR [options]

Clears the placement of ADDR: it is served wherever the mappable above it
is (every ingress node when none above is placed).

Options:
  --cluster               in the cluster's tree
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```

## sfcli ingress registry

```text
Usage: sfcli ingress registry COMMAND [options]

Place a registry in the ingress tree (docker login, push, pull)

Commands:
  set    Send HOST[:PORT] to a registry
  clear  Stop sending HOST[:PORT] to a registry

Run 'sfcli ingress registry COMMAND --help' for more about a command.
```

## sfcli ingress registry set

```text
Usage: sfcli ingress registry set HOST[:PORT] [options]

Places the registry (--registry ID) at HOST[:PORT], its authority: the
whole path of that host and port goes to the registry/forward Routable,
which ends TLS with the cluster's certificate and forwards to the
registry's owner node. A port other than 443 is set secured in the same
change. The registry is the tenant's (--tenant), or the cluster's built-in
one with --cluster.

Options:
  --cluster               the cluster's built-in registry, in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
  --registry ID           registry ID
```

## sfcli ingress registry clear

```text
Usage: sfcli ingress registry clear HOST[:PORT] [options]

Clears the registry Routable at HOST[:PORT]; the port settings stay.

Options:
  --cluster               in the cluster's tree (system administrators)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the tree of the scope is still at this revision
```
