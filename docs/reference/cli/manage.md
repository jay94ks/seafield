<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli manage

## sfcli manage

```text
sfcli --tenant TENANT manage tenant-storage [--node NODE] [--after CURSOR] (current ManageVolumes or ManageRegistry; own allowed root references only, not a Start/build grant)
sfcli [account options] --tenant TENANT manage lifecycle-uses --name NAME [--after CURSOR]
sfcli [account options] --tenant TENANT manage image-trust [--after CURSOR]
sfcli [account options] manage tasks [--node NODE] [--app APP] [--after CURSOR] [--all-tenants] (current tenant Read; defaults to selected tenant)
sfcli [account options] manage self-credentials (own public credentials; no tenant or system-admin requirement)
Global --reason TEXT / --incident-id ID / --approved-by ACCOUNT_ID bind display metadata to a new signed operation. Claimed approved-by grants no authority; result/resume preserve the original metadata.
sfcli [--config FILE] manage apply --request-id ID --change FILE
sfcli [--config FILE] manage result --request-id ID
sfcli [--config FILE] manage resume --request-id ID
sfcli [--config FILE] manage prune
sfcli --tenant TENANT manage app-source --app NAME [--deployment ID] [--revision VERSION] [--section source|local-services|overlays] [--raw]
sfcli --tenant TENANT manage app-revisions --app NAME [--deployment ID] [--after CURSOR]
Node storage metadata: add-node-storage, set-node-storage-policy, set-node-archive-default, drain-node-storage, remove-node-storage (system administrator; node storage provides typed convenience commands).
Lifecycle metadata: set-lifecycle-policy, put-lifecycle-script, retire-lifecycle-script, delete-lifecycle-script (tenant manage-services; signed staged artifact metadata only, no raw source/Secret in change files).
Registry metadata: put-registry, start-registry, stop-registry, delete-registry (explicit tenant/ID and record CAS; put/start require manage-registry and manage-volumes on the selected node). Stop/delete retain Volume data; a desired definition does not mean a live TLS node.
External registry metadata: put-external-registry, delete-external-registry (tenant manage-registry; Vault key references only, immutable authority/repository and record CAS). registry external-list/external-show read public references. App registry Secret use requires the original Group approval/Binding. External CA/credential is scoped to the OCI client, not daemon-wide trust. Unavailable credentials never fall back to anonymous.
Change file: {"schema":1,"action":"create-tenant","expected":0,"payload":{"ID":"example"}}
Actions: put-user, issue-initial-credential (owner fact only), add-credential, disable-credential, set-node-cli-policy, create-tenant, set-nodes, set-membership, set-trust, revoke-session, invite-node, promote-node, set-node-quota, reserve-task, drain-reservation, release-reservation, create-tun-network, drain-network, leave-tun-network, create-volume, acquire-volume, release-volume, begin-volume-backup, cancel-volume-backup, delete-volume-backup, begin-volume-restore, cancel-volume-restore, begin-app-upload, put-app-part, abort-app-upload, begin-app, down-app, rotate-app-history, rotate-ledger
Vault changes moved to sfcli secret (sfcli secret --help).
Requires auth: user. An existing request ID only queries its original result. Explicit resume submits that unchanged original. Prune removes only confirmed intents older than the current quorum ledger epoch; unknown intents are retained. It also drops local exec records whose owner node reports the exec finished; others stay.
```
