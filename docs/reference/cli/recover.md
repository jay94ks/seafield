<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli recover

## sfcli recover

```text
Usage: sfcli recover USER [options]

Asks for the card's serial and ten of its cells, on the terminal (never
with SFC_NONINTERACTIVE=1). A right answer replaces the card: the new one
is written first (--card-out, default recovery-card-SERIAL.png and .md),
then a new wallet key (--new-key NAME) or password (--new-password) goes on
the account, and each old login method can be turned off. More than three
wrong answers lock the card for good; then root on a majority of voters
issues a new one ('sfcli recovery approve USER').

Options:
  --card-out file  write the new card to this file (.png or .md)
  --new-key key    make this wallet key and add it to the account
  --new-password   set a new password instead of a key

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation
```
