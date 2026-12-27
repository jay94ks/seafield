<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli key

## sfcli key

```text
Usage: sfcli key COMMAND [options]

Keys live in ~/.sfc/wallet.bin, encrypted with the wallet password.
The first 'key create' or 'key import' makes the wallet and asks for a new
password. Private keys are never printed.

Commands:
  list    List keys
  create  Make a new key
  import  Add an existing private key (PKCS#8 Ed25519 PEM, locked or not)
  show    Show a key's public key
  passwd  Change the wallet password

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli key COMMAND --help' for more about a command.
```

## sfcli key list

```text
Usage: sfcli key list [options]

List keys
```

## sfcli key create

```text
Usage: sfcli key create NAME [options]

Make a new key
```

## sfcli key import

```text
Usage: sfcli key import NAME FILE [options]

Add an existing private key (PKCS#8 Ed25519 PEM, locked or not)
```

## sfcli key show

```text
Usage: sfcli key show NAME [options]

Show a key's public key
```

## sfcli key passwd

```text
Usage: sfcli key passwd [options]

Change the wallet password
```
