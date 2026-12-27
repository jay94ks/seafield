<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli wallet

## sfcli wallet

```text
sfcli wallet init [--wallet-password-fd FD --wallet-confirm-fd FD]
sfcli wallet generate --name NAME | import --name NAME --key-file PRIVATE.pem | list | public NAME
sfcli wallet passwd [--wallet-password-fd FD --new-wallet-password-fd FD --wallet-confirm-fd FD]
sfcli wallet status | recover [--abort]
Wallet commands use the Linux user's ~/.sfc independently of client configuration. Passwords use hidden TTY or distinct explicit FDs >=3; SFC_NONINTERACTIVE=1 forbids TTY prompts. No private key/password output.
```
