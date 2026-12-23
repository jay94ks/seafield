<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli recovery

## sfcli recovery

```text
Usage: sfcli recovery COMMAND [options]

Approve a new recovery card as root on a voter

Commands:
  approve  Add this voter's root approval for a new recovery card

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli recovery COMMAND --help' for more about a command.
```

## sfcli recovery approve

```text
Usage: sfcli recovery approve USER | --request-id ID [options]

Run as root on a voter, through its management socket. USER starts a
request (or joins the one in progress) and prints its ID; run
'sfcli recovery approve --request-id ID' as root on other voters. The
approval that reaches a majority of the voters makes the new card on this
node and writes it here (--card-out, default recovery-card-SERIAL.png and
.md); the old card stops working. Each approval asks for confirmation; -y
does not skip it.

Options:
  --card-out file  write the new card to this file (.png or .md)
  --request-id ID  join the request with this ID
  --socket socket  this node's management socket (default /run/sfcdp.sock)
```
