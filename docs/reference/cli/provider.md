<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli provider

## sfcli provider

```text
Usage: sfcli provider COMMAND [options]

An external provider account is connected once and used by every feature
that needs it: DNS records, VPS servers and ACME certificates. The key is
sealed by the voter you are connected to and is never shown again. Only
system administrators can use these commands.

Commands:
  account  Provider accounts

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli provider COMMAND --help' for more about a command.
```

## sfcli provider account

```text
Usage: sfcli provider account COMMAND [options]

Provider accounts

Commands:
  list        List provider accounts
  add         Connect a provider account
  rotate-key  Replace an account's key
  features    Turn an account's features on or off
  remove      Disconnect a provider account

Run 'sfcli provider account COMMAND --help' for more about a command.
```

## sfcli provider account list

```text
Usage: sfcli provider account list [options]

List provider accounts

Options:
  --feature feature  only accounts with this feature on (dns, vps-managed, vps-owned, acme)
```

## sfcli provider account add

```text
Usage: sfcli provider account add NAME [options]

The key depends on the vendor:
  hostinger            the API token, from --secret-file, standard input or a prompt
  iwinv                --access-key, and the secret key from --secret-file, standard input or a prompt
  letsencrypt(-staging) nothing; the voter makes the ACME account key. With
                       --access-key (an EAB key ID) the EAB HMAC key is read like a secret.

--token-expires is when the provider's token stops working (YYYY-MM-DD);
the web reminds the account's owner 14, 3 and 1 days before.

Options:
  --access-key KEY                                             the provider's access KEY (iwinv), or an ACME EAB key ID
  --agree-tos                                                  agree to the ACME CA's terms of service
  --email EMAIL                                                ACME account contact EMAIL
  --features features                                          comma list of features to turn on (dns, vps-managed, vps-owned, acme)
  --id ID                                                      operation ID (default: a new one)
  --secret-file FILE                                           read the token or secret key from FILE (default: standard input or a prompt)
  --token-expires YYYY-MM-DD                                   when the token stops working, YYYY-MM-DD ("none" clears it)
  --vendor hostinger, iwinv, letsencrypt, letsencrypt-staging  provider (hostinger, iwinv, letsencrypt, letsencrypt-staging)
```

## sfcli provider account rotate-key

```text
Usage: sfcli provider account rotate-key NAME [options]

The key depends on the vendor:
  hostinger            the API token, from --secret-file, standard input or a prompt
  iwinv                --access-key, and the secret key from --secret-file, standard input or a prompt
  letsencrypt(-staging) nothing; the voter makes the ACME account key. With
                       --access-key (an EAB key ID) the EAB HMAC key is read like a secret.

--token-expires is when the provider's token stops working (YYYY-MM-DD);
the web reminds the account's owner 14, 3 and 1 days before.

Options:
  --access-key KEY            the provider's access KEY (iwinv), or an ACME EAB key ID
  --id ID                     operation ID (default: a new one)
  --secret-file FILE          read the token or secret key from FILE (default: standard input or a prompt)
  --token-expires YYYY-MM-DD  when the token stops working, YYYY-MM-DD ("none" clears it)
```

## sfcli provider account features

```text
Usage: sfcli provider account features NAME [options]

--features is the whole new list. A feature something still uses (a VPS server, a DNS domain, a certificate) cannot be turned off.

Options:
  --features features     comma list of the features to have on
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the account list is still at this revision
```

## sfcli provider account remove

```text
Usage: sfcli provider account remove NAME [options]

Disconnect a provider account

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the account list is still at this revision
```
