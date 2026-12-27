<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli vps

## sfcli vps

```text
Usage: sfcli vps COMMAND [options]

A provider account with the vps-managed feature lets the cluster create and
manage VPS servers with the provider's API. Accounts and their keys are
managed with 'sfcli provider account'. Only system administrators can use
these commands.

Commands:
  account     Provider accounts
  catalog     Show the zones, images and instance types an account can create
  list        List VPS servers the cluster created
  create      Create a VPS server and add it to the cluster
  status      Show this month's cost of each VPS server
  set-cap     Change a VPS server's monthly cap and what happens over it
  stop        Power a VPS server off; it stays in the cluster
  start       Power a stopped VPS server on again
  delete      Delete a VPS server and its instance
  logs        Show the end of a VPS server's sfcd log, read by the leader over SSH
  login       Show the vendor's SSH login of a cluster-created VPS server that is still installing or joining
  retry-join  Have the leader run a VPS server's SSH install and join step now
  owned       Attach VPS servers you already own (Hostinger)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli vps COMMAND --help' for more about a command.
```

## sfcli vps account

```text
Usage: sfcli vps account COMMAND [options]

Accounts are connected, re-keyed and removed with 'sfcli provider account'; here are only their VPS settings.

Commands:
  list     List provider accounts
  set      Change an account's traffic price or registered SSH key
  ssh-key  Print the account SSH public key to register with the provider

Run 'sfcli vps account COMMAND --help' for more about a command.
```

## sfcli vps account list

```text
Usage: sfcli vps account list [options]

List provider accounts
```

## sfcli vps account set

```text
Usage: sfcli vps account set NAME [options]

--ssh-key-id is the provider's ID of the account SSH key ('sfcli vps account
ssh-key NAME' prints the public key to register). Servers created without
--script are installed over SSH with it. "" forgets it.

--guard-window, --guard-average and --guard-pattern tune the early traffic
guard, which stops a server about 15 minutes before its traffic would cross
its cap: the forecast window and the long average in minutes (0 = the
defaults, 5 and 60; the average at least twice the window), and whether
the month's daily pattern is used (on or off).

Options:
  --guard-average minutes  early traffic guard long average in minutes (0 = 60) (default -1)
  --guard-pattern on       use the month's daily pattern: on or off
  --guard-window minutes   early traffic guard window in minutes (0 = 5) (default -1)
  --id ID                  operation ID (default: a new one)
  --if-revision revision   only if the account list is still at this revision
  --ssh-key-id ID          provider ID of the registered account SSH key
  --traffic-price KRW      price of traffic above the free allowance, in KRW per GB (default -1)
```

## sfcli vps account ssh-key

```text
Usage: sfcli vps account ssh-key NAME [options]

Register the printed key in the provider console, then give its ID with
'sfcli vps account set NAME --ssh-key-id ID'. The private half stays sealed
in the cluster. 'sfcli provider account rotate-key NAME' makes a new one.
```

## sfcli vps catalog

```text
Usage: sfcli vps catalog ACCOUNT [options]

Reads the provider live through the voter you are connected to. Prices
include VAT. Instance types out of stock in a zone are shown as such.

Options:
  --all                     also show non-Linux images and test types
  --core-type SINGLE,MAXIO  only these core types, comma separated (SINGLE,MAXIO)
  --max-memory MiB          at most MiB of memory
  --max-vcpu N              at most N vCPUs
  --min-memory MiB          at least MiB of memory
  --min-vcpu N              at least N vCPUs
  --zone ZONE               only images and types of this ZONE
```

## sfcli vps list

```text
Usage: sfcli vps list [options]

List VPS servers the cluster created
```

## sfcli vps create

```text
Usage: sfcli vps create NAME [options]

The leader creates the server with the provider, which starts billing at
once, then installs sfcd of the leader's version and adds it as a server
named NAME. It joins as a non-voter; --voter promotes it after it joins.
Every 10 minutes the leader reads its traffic. When its projected monthly
charge passes --cap (judged once an hour of readings exists, or at once when
the charge so far already passes it), --cap-action stop (the default) takes
it out of DNS and powers it off 5 minutes later, with no drain: its apps stop
until you move them. --cap-action notify only shows it in 'sfcli vps status'.
See 'sfcli vps catalog ACCOUNT' for zone, image, type, key and script IDs.

Options:
  --account ACCOUNT  provider ACCOUNT
  --cap KRW          monthly charge cap in KRW
  --cap-action stop  over the cap: stop (no drain) or notify (default stop)
  --id ID            operation ID (default: a new one)
  --image IMAGE      Linux IMAGE ID
  --port PORT        SFCP PORT of the new server (default 7443)
  --script SCRIPT    user SCRIPT ID that enrolls over the cluster ingress (default: install over SSH)
  --type TYPE        instance TYPE ID
  --voter            promote to voter after it joins (needs --script)
  --zone ZONE        ZONE ID
```

## sfcli vps status

```text
Usage: sfcli vps status [options]

The leader reads each running server's traffic every 10 minutes and keeps
the numbers in memory only; after a leader change they start again from the
provider. A projection can stop a server only once an hour of readings
exists ('judgeable'). The account rows compare the provider's live bill with
the sum of our own counts.
```

## sfcli vps set-cap

```text
Usage: sfcli vps set-cap NAME [options]

--cap sets the monthly charge cap in KRW. --cap-action stop (the default)
powers the server off over the cap without a drain; notify keeps it running
and only shows it. Raising the cap above the recorded projection lets a
server stopped for its cap start again ('sfcli vps start').

Options:
  --cap KRW               monthly charge cap in KRW (default: keep)
  --cap-action stop       over the cap: stop (no drain) or notify (default: keep)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
```

## sfcli vps stop

```text
Usage: sfcli vps stop NAME [options]

First run 'sfcli node cordon NAME' and 'sfcli node drain NAME': only a
cordoned server whose latest drain moved every task can be stopped. A voter
can be stopped only if the other voters still survive one more failure.
The server goes to stopping, and after --dns-wait (the records' TTL) the
leader powers the instance off. The provider may still bill a stopped
server.

Taking the server's address off DNS is not automatic yet (the web does it
in a later release): until then remove it from your DNS records yourself
before stopping, and put it back after start.

Options:
  --dns-wait duration     wait this long after DNS is changed before powering off (up to 1h) (default 5m0s)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
```

## sfcli vps start

```text
Usage: sfcli vps start NAME [options]

The leader powers the instance on; once it runs the server is running again.
A server stopped for its monthly cap starts only once its cap is above the
projection recorded at the stop ('sfcli vps set-cap'), or in a later month.
Then run 'sfcli node uncordon NAME' to let work back onto it, and put its
address back into your DNS records (not automatic yet).

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
```

## sfcli vps delete

```text
Usage: sfcli vps delete NAME [options]

The leader deletes the instance with the provider, which ends billing, and
then forgets the server. This cannot be undone: the server's disk is gone.
A server that joined the cluster must leave it first with 'sfcli node drain
NAME' and 'sfcli node remove NAME'. A server that never joined (failed, or
still creating or installing) is deleted at once; one whose join started
but never finished (a learner with no vote and no work) has its join given
up first, then it is deleted.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
```

## sfcli vps logs

```text
Usage: sfcli vps logs NAME [options]

For a VPS server that is still installing or did not join: the leader logs in
over SSH the way it sets the server up (the provider's login, its setup key
or the account key) and returns 'systemctl is-active sfcd', the last
--lines lines of 'journalctl -u sfcd', the sfcd processes and the end of
the SSH join's output (/var/log/sfc-join.log: a join runs over SSH, not as
the service, so the journal does not have it). The login never leaves the leader,
and nothing on the server is changed. A server that runs as a node can be
read with 'sfcli node logs' as well. At most 48 KiB of the log's end comes
back.

Options:
  --lines int  journal lines to read (1 to 1000) (default 200)
```

## sfcli vps login

```text
Usage: sfcli vps login NAME [options]

For a slow or failed join: the leader reads the login the vendor gave the
instance (user and password) and shows it with the server's address and,
once the leader has logged in, the SHA256 fingerprint of the host key it
pinned. Log in with it to look at or finish the install by hand; when the
join completes, the server goes on the usual way. The password is the
server's root login: keep it out of shared terminals and logs. Only while
the server is installing; system administrators with the vps-login
operation.
```

## sfcli vps retry-join

```text
Usage: sfcli vps retry-join NAME [options]

The leader runs the server's SSH step (install sfcd if missing, join, enable
the sfcd service) within a few seconds instead of at its next paced try. It
changes no record; 'sfcli vps logs NAME' shows what happened. Only while the
server is installing; system administrators with the vps-retry-join
operation.
```

## sfcli vps owned

```text
Usage: sfcli vps owned COMMAND [options]

An owned VPS is one you bought and renew yourself at the provider. The
cluster only attaches it: it never buys, renews or deletes it. Renewal and
billing stay in the provider's panel. Owned servers and their accounts are
shown only here, never with the VPS servers the cluster creates.

Commands:
  account  Owned-VPS provider accounts
  list     List attached owned VPS servers
  status   Show this month's bandwidth and the remaining subscription of owned VPS servers
  attach   Attach an owned VPS as server NAME
  set      Change what happens before an owned VPS runs out of bandwidth
  detach   Forget an attached owned VPS

Run 'sfcli vps owned COMMAND --help' for more about a command.
```

## sfcli vps owned account

```text
Usage: sfcli vps owned account COMMAND [options]

Accounts are connected with 'sfcli provider account add NAME --vendor hostinger --features vps-owned'.

Commands:
  list  List owned-VPS provider accounts

Run 'sfcli vps owned account COMMAND --help' for more about a command.
```

## sfcli vps owned account list

```text
Usage: sfcli vps owned account list [options]

List owned-VPS provider accounts
```

## sfcli vps owned list

```text
Usage: sfcli vps owned list [options]

List attached owned VPS servers
```

## sfcli vps owned status

```text
Usage: sfcli vps owned status [options]

The leader reads each running owned VPS from the provider every 15 minutes
(bandwidth) and once a day (subscription). Only the remaining period is
shown; renew in the provider's panel.
```

## sfcli vps owned attach

```text
Usage: sfcli vps owned attach NAME [options]

Attach the provider's VPS --instance of --account as server NAME. Choose how
sfcd gets there:

  --ssh            the leader installs sfcd over SSH with the account's key
                   (the server never votes: its host key is trusted on first use)
  (default)        you run the install command on the VPS
                   (docs/reference/vps-enroll.md "설치 명령")
  --existing NODE  sfcd already runs there and NODE joined; only bind the record

The VPS itself is not changed, bought or renewed.

Options:
  --account ACCOUNT     owned-VPS ACCOUNT
  --existing NODE       bind the joined server NODE (NAME must be NODE)
  --id ID               operation ID (default: a new one)
  --instance ID         the provider's VPS ID
  --near-limit exclude  before the monthly bandwidth runs out: exclude (leave DNS and routing) or low-weight (default exclude)
  --port PORT           SFCP PORT of the new server (not with --existing) (default 7443)
  --ssh                 install sfcd over SSH
  --voter               promote to voter after joining (manual install only)
```

## sfcli vps owned set

```text
Usage: sfcli vps owned set NAME [options]

Change what happens before an owned VPS runs out of bandwidth

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
  --near-limit exclude    exclude (leave DNS and routing) or low-weight
  --restore               end the traffic hold now (not held again this month)
```

## sfcli vps owned detach

```text
Usage: sfcli vps owned detach NAME [options]

Forget the record that binds the provider's VPS to server NAME. The VPS keeps
running and stays yours at the provider; remove or cancel it in the
provider's panel if you no longer need it. A server that joined stays in the
cluster until 'sfcli node drain NAME' and 'sfcli node remove NAME'.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the server list is still at this revision
```
