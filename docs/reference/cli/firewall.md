<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli firewall

## sfcli firewall

```text
Usage: sfcli firewall COMMAND [options]

Show or change the cluster firewall every managed node applies (system administrator)

Commands:
  show    Show the cluster's default policy and shared rules
  allow   Let traffic in on every managed node
  deny    Drop traffic on every managed node
  update  Change one cluster rule; fields not given stay as they are
  remove  Remove cluster rules by ID
  policy  Set the default for traffic no rule matches; nodes that inherit follow it

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli firewall COMMAND --help' for more about a command.
```

## sfcli firewall show

```text
Usage: sfcli firewall show [options]

Show the cluster's default policy and shared rules
```

## sfcli firewall allow

```text
Usage: sfcli firewall allow tcp/PORT|udp/PORT|icmp|any [--from PREFIX]... [--required] [options]

Let traffic in on every managed node

Options:
  --comment string  a short note
  --from prefix     source prefix such as 192.168.1.0/24; repeat for more (default: anywhere)
  --id ID           operation ID (default: a new one)
  --required        checked before every node's own rules, so no node can override it
```

## sfcli firewall deny

```text
Usage: sfcli firewall deny tcp/PORT|udp/PORT|icmp|any [--from PREFIX]... [--required] [options]

Drop traffic on every managed node

Options:
  --comment string  a short note
  --from prefix     source prefix such as 192.168.1.0/24; repeat for more (default: anywhere)
  --id ID           operation ID (default: a new one)
  --required        checked before every node's own rules, so no node can override it
```

## sfcli firewall update

```text
Usage: sfcli firewall update RULE [--action allow|deny] [--match tcp/PORT|...] [--from PREFIX]... [--from-anywhere] [--required=true|false] [--comment TEXT] [options]

Change one cluster rule; fields not given stay as they are

Options:
  --action string   allow or deny
  --comment string  a short note (empty with --comment '' clears it)
  --from prefix     source prefix; replaces the rule's sources; repeat for more
  --from-anywhere   match every source
  --id ID           operation ID (default: a new one)
  --match string    tcp/PORT, udp/PORT, a range, icmp or any
  --required        whether nodes may override the rule (false: they may)
```

## sfcli firewall remove

```text
Usage: sfcli firewall remove RULE... [options]

Remove cluster rules by ID

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli firewall policy

```text
Usage: sfcli firewall policy return|drop [options]

Set the default for traffic no rule matches; nodes that inherit follow it

Options:
  --id ID  operation ID (default: a new one)
```
