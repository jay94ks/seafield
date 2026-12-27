Frozen output of the 0.1.2.x release-branch exporter (`cluster export`, via
`exportsnapshot.Run` over one fixture fact per kind and a fake sealer). It
holds no real secret: the sealed boxes are placeholders. `TestBundleFromThe012LineReadsAndPlansOnMain`
reads it with this line's importer, so a format drift between the two lines
breaks the build here instead of the migration. Regenerate it only when the
bundle format changes on purpose, on both lines in the same change.

The fixture is in the per-voter box format (one box per voter, the bundle
names the import window); its boxes are placeholders.
The release-line exporter must write the same files (same writer, same format).

`network-dns.json` was added when main's importer learned that kind: the other files
are unchanged and the manifest lists the one extra item (the release exporter writes
the same file for the same fact).

`cluster-firewall.json`, `egress.json`, `dns-upstreams.json` and `dns-records.json` were added the same way, for those importers.

`backup-stores.json`, `diagnostics-read.json`, `image-merge.json` and
`node-shell.json` are the items a 0.1.2.x cluster's export wrote for one of
each.

`checker-policies.json`, `image-build-policies.json`, `image-build-contexts.json`
and `access-settings.json` are items the release exporter wrote for a 0.1.2.x
cluster that holds one of each.

`virtual-apps.json` and `vpn-addresses.json` hold one fixture item each, added
with those kinds.

`quotas.json` holds one fixture item, because main's reader needs one file per kind it
imports; the manifest lists it.
