<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli context

## sfcli context

```text
Usage: sfcli context COMMAND [options]

A context is one way to reach a cluster: an endpoint, the cluster's ID,
and default user and tenant. Contexts live in ~/.sfc/config.yaml; the node
keys you confirmed live in ~/.sfc/trust/. Neither grants anything on the
node.

Commands:
  add     Add a context and confirm the node's key
  list    List contexts
  use     Make a context the current one
  show    Show a context and the node keys trusted for its cluster
  set     Change a context's endpoint, default user, tenant or wallet key
  remove  Forget a context
  trust   Trust another node of a context's cluster, or forget one

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli context COMMAND --help' for more about a command.
```

## sfcli context add

```text
Usage: sfcli context add NAME [ENDPOINT] [options]

ENDPOINT is sfcp://HOST:PORT, unix:///PATH or /PATH; the default is
unix:///run/sfcdp.sock. The CLI asks the node who it is and shows its key
fingerprint; type yes only if it matches what the node's administrator
gives you ('sfcd identity show DIR' on the node). With --key the key is compared
instead, so no question is asked. -y does not skip this check.

--user and --tenant set the context's default user and tenant. The first
context becomes the current one.

Options:
  --key key         expected node public key (64 hex characters), confirmed out of band
  --wallet-key key  wallet key 'sfcli login' uses by default
```

## sfcli context list

```text
Usage: sfcli context list [options]

List contexts
```

## sfcli context use

```text
Usage: sfcli context use NAME [options]

Make a context the current one
```

## sfcli context show

```text
Usage: sfcli context show [NAME] [options]

Show a context and the node keys trusted for its cluster
```

## sfcli context set

```text
Usage: sfcli context set NAME [options]

Only the options given change: --endpoint, --user, --tenant and --wallet-key.
An empty value clears it, such as --tenant ''. --endpoint is for a node whose
address changed ('sfcli node set-endpoint'); trust it at the new address with
'sfcli context trust NAME' before the next command.

Options:
  --endpoint endpoint  new endpoint (sfcp://HOST:PORT, unix:///PATH or /PATH)
  --wallet-key key     default wallet key for 'sfcli login'
```

## sfcli context remove

```text
Usage: sfcli context remove NAME [options]

Removes the context from this computer. Saved logins and operations stay; nothing changes on the server.
```

## sfcli context trust

```text
Usage: sfcli context trust NAME [ENDPOINT] [options]

Asks the node at ENDPOINT (default: the context's endpoint) who it is and,
after you confirm its key, trusts it for the context's cluster. Use this
when a node is added, moves, or the context's own node was reinstalled
(forget the old key first with --forget NODE).

Options:
  --forget node  stop trusting this node instead
  --key key      expected node public key (64 hex characters), confirmed out of band
```
