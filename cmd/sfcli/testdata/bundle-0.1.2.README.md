Frozen output of the 0.1.2.x release-branch exporter (`cluster export`, via
`exportsnapshot.Run` over one fixture fact per kind and a fake sealer). It
holds no real secret: the sealed boxes are placeholders. `TestBundleFromThe012LineReadsAndPlansOnMain`
reads it with this line's importer, so a format drift between the two lines
breaks the build here instead of the migration. Regenerate it only when the
bundle format changes on purpose, on both lines in the same change.
