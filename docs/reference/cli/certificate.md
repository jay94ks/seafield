<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli certificate

## sfcli certificate

```text
Usage: sfcli certificate COMMAND [options]

Certificates are stored once for the whole cluster, with no name: the ID
is the SHA-256 of the leaf certificate. Each host of a certificate inside a
registered domain (sfcli domain) is linked to the certificate that expires
last, one per key family (ECDSA, RSA). Ingress and the registry pick
certificates by host. Only system administrators can change the store. The
private key is sealed by the node; sfcli never stores it.

Commands:
  list     List certificates
  show     Show a certificate by ID, host, or issuer and serial
  import   Upload a certificate and its private key (the pair export writes)
  export   Take a certificate and its private key out of a cluster backup file
  delete   Delete an unlinked or pending-destroy certificate
  disable  Drop every link of a certificate at once (a leaked key)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli certificate COMMAND --help' for more about a command.
```

## sfcli certificate list

```text
Usage: sfcli certificate list [options]

List certificates

Options:
  --host host  only certificates whose names cover this host
  --pending    only pending-destroy certificates
  --unlinked   only unlinked certificates
```

## sfcli certificate show

```text
Usage: sfcli certificate show ID|HOST [options]

Shows one certificate. The argument is an ID (12 or more characters) or a
host; a host shows the certificate linked to it for each key family (the
exact host first, then a one-level wildcard). With --issuer and --serial and
no argument, the certificate with that issuer DN (or CN, when only one
matches) and serial number.

Options:
  --issuer DN      issuer DN or CN
  --serial number  serial number in hex (colons allowed)
```

## sfcli certificate import

```text
Usage: sfcli certificate import [options]

Uploads a PEM certificate chain and its private key. The store reads the
hosts from the leaf (DNS and IP names, or the subject CN when there are
none) and links them. The key is read once and sent through the protected
input path; it is never saved on this computer. Use --key - to read the key
from standard input. A certificate already in the store is reported, not
uploaded again.

Options:
  --chain file  PEM certificate chain file, leaf first
  --id ID       operation ID (default: a new one)
  --key file    PEM private key file, or - for standard input
```

## sfcli certificate export

```text
Usage: sfcli certificate export ID [options]

Reads a cluster backup file (sfcli cluster backup create) with its backup
key, finds the certificate whose record ID (16 hex digits, as `certificate list` shows)
or leaf fingerprint starts with ID, and writes its chain and private key as
PEM files into --out, which must not hold them yet: <id>.chain.pem and
<id>.key.pem, both mode 0600. It needs no server.

A backup holds the certificates its voter held when it was made; the ones
that voter held no body for are not in it (the backup's summary says how many).

The backup file is the encrypted copy to keep. The exported key file is
plain PEM: put it back with
  sfcli certificate import --chain <id>.chain.pem --key <id>.key.pem
and delete it, or keep it only where the backup key is kept.

Options:
  --backup file                cluster backup file
  --backup-key-file file       backup key file (32 bytes or 64 hex digits, mode 0600)
  --backup-password-file file  read the backup password from this file (mode 0600) instead of the terminal
  --out directory              directory to write the PEM files into
```

## sfcli certificate delete

```text
Usage: sfcli certificate delete ID [options]

Delete an unlinked or pending-destroy certificate

Options:
  --id ID   operation ID (default: a new one)
  --unlink  delete a linked certificate too: its hosts move to the next best certificate, or have none
```

## sfcli certificate disable

```text
Usage: sfcli certificate disable ID [options]

Drop every link of a certificate at once (a leaked key)

Options:
  --id ID  operation ID (default: a new one)
```
