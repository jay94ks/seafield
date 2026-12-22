# Recorded compat bundles

Bundles replay only on builds of the same app/compat version (the table in
internal/buildinfo/compat.go). 0.2 is a fresh cluster whose operating data is
re-registered (adopt), so it does not replay the v0.1.0 bundle (Jay 2026-12-22:
once lab is on 0.2 the 0.1 compatibility is not needed; the bundle can then be
deleted). The first 0.2 bundle is recorded at the 0.2.0 release commit with
SFC_COMPAT_RECORD=v0.2.0 go test ./tests/compat -run TestReplayScenario.

The between replay (tools/compat-between.sh, the throwaway `between` bundle)
is enforced only once a release bundle of the same compat version is recorded
here: compat duty for a version starts at its first release, as it did for 0.1
at 0.1.0 (Jay 2026-12-22). Until v0.2.0 is recorded, 0.2 development builds may
still change the stored format, and the replay says so and skips.
