#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# pinned-clone.sh REPO TAG COMMIT DIR: put TAG of REPO, which must be COMMIT,
# in DIR (a new directory), from a local cache when it has COMMIT.
#
# The engine and package builds need the pinned upstream sources (Moby,
# containerd, runc). Fetching them on every build made builds wait on the
# network (lab 2026-11-29: a builder hung on the Moby clone for 34 minutes).
# The cache keeps one shallow bare repository per commit under
# SFC_SOURCE_CACHE (default ~/.cache/sfc-sources); the commit id is checked
# before a fetch enters the cache and again after DIR is made, so a cache
# entry can be reused but never trusted blindly. A fetch gives up on a
# transfer slower than 1 KiB/s for 60 seconds and is tried 3 times.
set -euo pipefail
repo=${1:?usage: pinned-clone.sh REPO TAG COMMIT DIR}
tag=${2:?usage: pinned-clone.sh REPO TAG COMMIT DIR}
commit=${3:?usage: pinned-clone.sh REPO TAG COMMIT DIR}
dir=${4:?usage: pinned-clone.sh REPO TAG COMMIT DIR}
[ -e "$dir" ] && { echo "pinned-clone.sh: $dir already exists" >&2; exit 2; }
case $commit in *[!0-9a-f]* | "") echo "pinned-clone.sh: bad commit $commit" >&2; exit 2 ;; esac

cache=${SFC_SOURCE_CACHE:-${HOME:-/tmp}/.cache/sfc-sources}
entry=$cache/$commit.git
g() { git -c advice.detachedHead=false -c http.lowSpeedLimit=1024 -c http.lowSpeedTime=60 "$@"; }

if [ ! -d "$entry" ]; then
	mkdir -p "$cache"
	tmp=$(mktemp -d "$cache/.fetch.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT
	ok=
	for try in 1 2 3; do
		rm -rf "$tmp/r.git"
		if g clone -q --bare --depth 1 --branch "$tag" "$repo" "$tmp/r.git"; then
			ok=1
			break
		fi
		echo "pinned-clone.sh: fetching $repo $tag failed (try $try of 3)" >&2
		sleep $((try * 5))
	done
	[ -n "$ok" ] || { echo "pinned-clone.sh: could not fetch $repo $tag" >&2; exit 4; }
	got=$(git -C "$tmp/r.git" rev-parse "$tag^{commit}")
	[ "$got" = "$commit" ] || { echo "pinned-clone.sh: $repo $tag is $got, pinned $commit" >&2; exit 3; }
	# Another build may have filled the entry meanwhile; either copy is the
	# same commit.
	mv -T "$tmp/r.git" "$entry" 2>/dev/null || true
fi

g clone -q --branch "$tag" "file://$entry" "$dir"
got=$(git -C "$dir" rev-parse HEAD)
[ "$got" = "$commit" ] || { echo "pinned-clone.sh: cached $tag is $got, pinned $commit (remove $entry)" >&2; exit 3; }
