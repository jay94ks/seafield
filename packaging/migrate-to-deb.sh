#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# migrate-to-deb.sh [--yes] [--engine-stop] DEB_DIR
# migrate-to-deb.sh --rollback BACKUP_DIR
# migrate-to-deb.sh --cleanup-compat
#
# Moves a node that was installed by hand or from the tar.gz (binaries under
# /usr/local, units under /etc/systemd/system) to the deb packages, keeping the
# node's identity and cluster state. Run as root on the node.
#
# DEB_DIR holds sfcli_<v>_<arch>.deb and sfcd_<v>_<arch>.deb of one version,
# and sfc-web-image_<v>_<arch>.deb on a node that runs cluster apps.
#
# Without --yes it only prints what it found and what it would do. With --yes:
#   1. backs up the old units, drop-ins and /usr/local files to
#      /var/backups/sfc-migrate-<time>/ (with a manifest for --rollback)
#   2. stops sfcd, then sfed. sfed keeps the containers running across its
#      restart (live-restore); --engine-stop instead stops this server's
#      containers and sfed with the old sfcd engine-stop (for a re-init)
#   3. disables the old units, moves the old files away
#   4. dpkg -i the packages (a first install: no unit is started by dpkg)
#   5. keeps the old engine paths as links (see below), starts sfed, runs
#      sfcd check, enables and starts sfed and sfcd
#   6. checks that the units, the running daemons and the PATH lookups all come
#      from the package, that nothing for sfc is left under /usr/local or
#      /etc/systemd/system, and that no other package changed
#
# Containers that keep running were started by the old install: containerd
# recorded each one's shim and runtime by path (shim-binary-path,
# options.json under /run/sfe/containerd). If those paths are gone when the
# new sfed starts, containerd drops the container while its processes run on
# unmanaged. So /usr/local/lib/sfc/bin keeps links to the package's engine
# binaries until no running container uses the old paths; --cleanup-compat
# removes them then (after the containers were recreated, or a reboot).
#
# It never touches /etc/sfc, /var/lib/sfc, /etc/sfe or /var/lib/sfe, never
# removes another package, and never calls apt (install-packages.md 3, X23).
set -euo pipefail

say() { printf 'migrate-to-deb: %s\n' "$*"; }
die() { printf 'migrate-to-deb: error: %s\n' "$*" >&2; exit 1; }

yes=0 enginestop=0 rollback='' cleanup=0
while [ $# -gt 0 ]; do
	case $1 in
	--yes) yes=1 ;;
	--engine-stop) enginestop=1 ;;
	--rollback) rollback=${2:?--rollback needs BACKUP_DIR}; shift ;;
	--cleanup-compat) cleanup=1 ;;
	-h | --help) sed -n '3,37p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	-*) die "unknown option $1" ;;
	*) break ;;
	esac
	shift
done
[ "$(id -u)" = 0 ] || die "run as root"
[ -d /run/systemd/system ] || die "systemd is not running"
command -v dpkg >/dev/null || die "dpkg not found: this is for Debian and Ubuntu"

config=/etc/sfc/node.yaml
units=(sfcd sfed)
# Files the old install may have put down. Anything else under /usr/local
# that names sfc is reported, not removed.
# The tar.gz tree (packaging/tar.sh) plus what older hand installs had.
local_files=(/usr/local/bin/sfcd /usr/local/bin/sfcli /usr/local/bin/sfed /usr/local/bin/sfe-runc /usr/local/bin/sfe-init
	/usr/local/share/man/man1/sfcli.1.gz /usr/local/share/man/man8/sfcd.8.gz)
local_dirs=(/usr/local/lib/sfc /usr/local/share/sfc /usr/local/share/doc/sfcli /usr/local/share/doc/sfcd /usr/local/share/doc/sfc-web-image)

others() { dpkg-query -W -f '${Package} ${Version} ${db:Status-Abbrev}\n' | grep -vE '^(sfcli|sfcd|sfc-web-image) ' | LC_ALL=C sort; }
owned() { dpkg -S "$1" >/dev/null 2>&1; }
unit_path() { systemctl show -P FragmentPath "$1.service" 2>/dev/null || true; }
dropins() { systemctl show -P DropInPaths "$1.service" 2>/dev/null | tr ' ' '\n' | grep -v '^$' || true; }
exe_of() { local p; p=$(systemctl show -P MainPID "$1.service" 2>/dev/null || echo 0); [ "${p:-0}" != 0 ] && readlink "/proc/$p/exe" || true; }

compat_dir=/usr/local/lib/sfc/bin
compat_bins=(containerd containerd-shim-runc-v2 runc sfe-runc sfe-init)
# Running containers or processes that still name the old engine paths.
old_users() {
	grep -rlsF /usr/local/lib/sfc/ /run/sfe/containerd 2>/dev/null | sed 's|/[^/]*$||' | sort -u || true
	pgrep -af '^/usr/local/lib/sfc/' || true
}
sfc_named() { find /usr/local /etc/systemd/system -path '*.wants' -prune -o \( -name '*sfc*' -o -name 'sfe*' \) -print 2>/dev/null || true; }

wait_active() { # wait_active UNIT SECONDS
	local i
	for ((i = 0; i < $2; i++)); do
		systemctl is-active --quiet "$1" && return 0
		sleep 1
	done
	return 1
}

# ---------------------------------------------------------------- rollback
if [ -n "$rollback" ]; then
	[ -f "$rollback/manifest" ] || die "$rollback/manifest not found"
	say "rollback from $rollback"
	say "removing the packages stops this server's containers (sfcd prerm runs engine-stop)"
	systemctl stop sfcd || true
	dpkg -r sfc-web-image sfcd sfcli
	while IFS= read -r path; do
		[ -n "$path" ] || continue
		rm -rf "$path"
		mkdir -p "$(dirname "$path")"
		cp -a "$rollback/files$path" "$path"
		say "restored $path"
	done <"$rollback/manifest"
	# Back to the enable state from before the move: the package units were
	# enabled with systemctl, so dpkg -r may leave their wants links.
	systemctl daemon-reload
	systemctl disable --quiet sfcd.service sfed.service 2>/dev/null || true
	mapfile -t was < <(grep -v '^$' "$rollback/enabled" 2>/dev/null || true)
	[ ${#was[@]} = 0 ] || systemctl enable --quiet "${was[@]}"
	systemctl daemon-reload
	systemctl start sfed
	wait_active sfed 60 || die "sfed did not start; see journalctl -u sfed"
	systemctl start sfcd
	wait_active sfcd 60 || die "sfcd did not start; see journalctl -u sfcd"
	say "rolled back; sfed and sfcd run from $(dirname "$(exe_of sfcd)")"
	exit 0
fi

# ---------------------------------------------------------------- cleanup
if [ $cleanup = 1 ]; then
	[ -f "$compat_dir/.compat" ] || die "$compat_dir holds no compat links from this script"
	users=$(old_users)
	if [ -n "$users" ]; then
		say "still in use by (recreate these containers or reboot first):"
		printf '%s\n' "$users" | sed 's/^/  /'
		exit 1
	fi
	rm -rf /usr/local/lib/sfc
	say "removed /usr/local/lib/sfc (compat links)"
	exit 0
fi

# ---------------------------------------------------------------- survey
dir=${1:?usage: migrate-to-deb.sh [--yes] [--engine-stop] DEB_DIR}
[ -f "$config" ] || die "$config not found: this node was never set up, install the packages normally"
arch=$(dpkg --print-architecture)
shopt -s nullglob
cli=("$dir"/sfcli_*_"$arch".deb)
daemon=("$dir"/sfcd_*_"$arch".deb)
web=("$dir"/sfc-web-image_*_"$arch".deb)
shopt -u nullglob
[ ${#cli[@]} = 1 ] || die "need exactly one sfcli_*_$arch.deb in $dir (found ${#cli[@]})"
[ ${#daemon[@]} = 1 ] || die "need exactly one sfcd_*_$arch.deb in $dir (found ${#daemon[@]})"
[ ${#web[@]} -le 1 ] || die "more than one sfc-web-image deb in $dir"
version=$(dpkg-deb -f "${daemon[0]}" Version)
[ "$(dpkg-deb -f "${cli[0]}" Version)" = "$version" ] || die "sfcli and sfcd debs are different versions"
debs=("${cli[0]}" "${daemon[0]}")
if [ ${#web[@]} = 1 ]; then
	[ "$(dpkg-deb -f "${web[0]}" Version)" = "$version" ] || die "sfc-web-image deb is a different version"
	debs+=("${web[0]}")
elif [ -d /usr/local/lib/sfc/images/sfc-web ]; then
	die "this node has /usr/local/lib/sfc/images/sfc-web but $dir has no sfc-web-image deb"
fi
if dpkg-query -W -f '${Status}' sfcd 2>/dev/null | grep -q 'install ok installed'; then
	die "sfcd is already installed from a package; upgrade with dpkg -i or apt instead"
fi

backup_list=()
remove_list=()
for u in "${units[@]}"; do
	f=$(unit_path "$u")
	if [ -n "$f" ] && [ -e "$f" ]; then
		case $f in
		/etc/systemd/system/* | /usr/local/lib/systemd/system/*)
			owned "$f" && die "$f belongs to a package"
			backup_list+=("$f") remove_list+=("$f")
			;;
		*) die "$u.service comes from $f, which this script does not know how to replace" ;;
		esac
	fi
	while IFS= read -r d; do
		[ -n "$d" ] || continue
		backup_list+=("$d") remove_list+=("$d")
	done < <(dropins "$u")
done
for f in "${local_files[@]}"; do
	[ -e "$f" ] || [ -L "$f" ] || continue
	owned "$f" && die "$f belongs to a package"
	backup_list+=("$f") remove_list+=("$f")
done
for d in "${local_dirs[@]}"; do
	[ -d "$d" ] || continue
	backup_list+=("$d") remove_list+=("$d")
done
enabled=()
for u in "${units[@]}"; do
	systemctl is-enabled --quiet "$u.service" 2>/dev/null && enabled+=("$u.service")
done
extra=
while IFS= read -r f; do
	keep=1
	for r in "${remove_list[@]}"; do
		case $f in "$r" | "$r"/* | "${r%/*}") keep=0 ;; esac
	done
	[ $keep = 0 ] || extra+="$f"$'\n'
done < <(sfc_named)

say "packages: ${debs[*]##*/} (version $version)"
say "running: sfcd $(exe_of sfcd) / sfed $(exe_of sfed)"
say "enabled units: ${enabled[*]:-none}"
say "will back up and remove:"
printf '  %s\n' "${remove_list[@]:-nothing}"
[ -z "$extra" ] || { say "other sfc files left in place (check them by hand):"; printf '%s' "$extra" | sed 's/^/  /'; }
if [ $enginestop = 1 ]; then
	say "containers: stopped with engine-stop (--engine-stop)"
else
	say "containers: kept running (sfed live-restore)"
fi
say "kept as they are: /etc/sfc, /var/lib/sfc, /etc/sfe, /var/lib/sfe"
if [ $yes = 0 ]; then
	say "dry run; add --yes to do it"
	exit 0
fi

# ---------------------------------------------------------------- back up
backup=/var/backups/sfc-migrate-$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$backup/files"
chmod 0700 "$backup"
: >"$backup/manifest"
for p in "${backup_list[@]}"; do
	mkdir -p "$backup/files$(dirname "$p")"
	cp -a "$p" "$backup/files$p"
	echo "$p" >>"$backup/manifest"
done
: >"$backup/enabled"
[ ${#enabled[@]} = 0 ] || printf '%s\n' "${enabled[@]}" >"$backup/enabled"
others >"$backup/packages-before"
# --rollback runs from the backup, so it works after DEB_DIR is gone.
install -m 0755 "$0" "$backup/migrate-to-deb.sh"
say "backup: $backup"

# ---------------------------------------------------------------- stop
old_sfcd=$(exe_of sfcd)
[ -n "$old_sfcd" ] || old_sfcd=$(command -v sfcd || true)
say "stopping sfcd"
systemctl stop sfcd.service || true
if [ $enginestop = 1 ]; then
	[ -n "$old_sfcd" ] && [ -x "$old_sfcd" ] || die "no old sfcd to run engine-stop with"
	say "engine-stop: stopping this server's containers and sfed"
	"$old_sfcd" --config "$config" engine-stop
fi
say "stopping sfed"
systemctl stop sfed.service || true
for u in "${enabled[@]}"; do systemctl disable --quiet "$u" || true; done

# ---------------------------------------------------------------- swap
for p in "${remove_list[@]}"; do rm -rf "$p"; done
for u in "${units[@]}"; do rmdir "/etc/systemd/system/$u.service.d" 2>/dev/null || true; done
systemctl daemon-reload
say "installing ${debs[*]##*/}"
dpkg -i "${debs[@]}"
if [ $enginestop = 0 ]; then
	# Before sfed starts: containerd reloads the running containers by the
	# paths it recorded (see the header).
	mkdir -p "$compat_dir"
	for b in "${compat_bins[@]}"; do ln -sfn "/usr/lib/sfc/bin/$b" "$compat_dir/$b"; done
	echo "links kept by migrate-to-deb.sh for containers started before the move; remove with --cleanup-compat" >"$compat_dir/.compat"
fi
systemctl daemon-reload
hash -r

for u in "${units[@]}"; do
	f=$(unit_path "$u")
	[ "$f" = "/usr/lib/systemd/system/$u.service" ] || die "$u.service now comes from '$f', not the package (rollback: $backup/migrate-to-deb.sh --rollback $backup)"
	[ -z "$(dropins "$u")" ] || die "$u.service still has drop-ins: $(dropins "$u")"
done

# ---------------------------------------------------------------- start
say "starting sfed"
started=$(date +%s)
systemctl start sfed.service
wait_active sfed 120 || die "sfed did not start; journalctl -u sfed (rollback: $backup/migrate-to-deb.sh --rollback $backup)"
say "sfcd check"
/usr/lib/sfc/bin/sfcd --config "$config" check || die "sfcd check failed (rollback: $backup/migrate-to-deb.sh --rollback $backup)"
systemctl enable --quiet sfed.service sfcd.service
systemctl start sfcd.service
wait_active sfcd 120 || die "sfcd did not start; journalctl -u sfcd (rollback: $backup/migrate-to-deb.sh --rollback $backup)"
sleep 5
systemctl is-active --quiet sfcd || die "sfcd stopped again; journalctl -u sfcd (rollback: $backup/migrate-to-deb.sh --rollback $backup)"

# ---------------------------------------------------------------- verify
fail=0
for u in "${units[@]}"; do
	e=$(exe_of "$u")
	case $e in
	/usr/lib/sfc/bin/"$u") say "ok: $u runs $e" ;;
	*) say "FAIL: $u runs '$e'"; fail=1 ;;
	esac
done
for b in sfcd sfcli; do
	p=$(command -v "$b" || true)
	if [ "$p" = "/usr/bin/$b" ]; then
		say "ok: $b on PATH is $p"
	else
		say "FAIL: $b on PATH is '$p'"
		fail=1
	fi
done
# containerd must have taken back every container: a dropped one shows as
# "failed to load shim" in the engine log.
if journalctl -u sfed --since "@$started" --no-pager 2>/dev/null | grep -q 'failed to load shim'; then
	say "FAIL: the engine dropped running containers:"
	journalctl -u sfed --since "@$started" --no-pager | grep 'failed to load shim' | sed 's/^/  /'
	say "their processes may run unmanaged; stop them with: systemctl stop sfcd; sfcd --config $config engine-stop; systemctl start sfed sfcd"
	fail=1
fi
if [ -f "$compat_dir/.compat" ]; then
	if [ -n "$(old_users)" ]; then
		say "note: $compat_dir keeps links to the package binaries for the containers started before the move; once they are recreated (or after a reboot) run: $0 --cleanup-compat"
	else
		rm -rf /usr/local/lib/sfc
		say "ok: no container uses the old engine paths; removed the compat links"
	fi
fi
left=$(sfc_named | grep -v '^/usr/local/lib/sfc\(/\|$\)' || true)
[ -z "$left" ] || { say "files that name sfc outside the package (not from this install?):"; printf '%s\n' "$left" | sed 's/^/  /'; }
say "/etc/sfc holds (by hand, not from the package):"
find /etc/sfc -maxdepth 2 | LC_ALL=C sort | sed 's/^/  /'
others >"$backup/packages-after"
if diff -u "$backup/packages-before" "$backup/packages-after"; then
	say "ok: no other package changed"
else
	say "FAIL: other packages changed (above)"
	fail=1
fi
[ $fail = 0 ] || die "verification failed (rollback: $backup/migrate-to-deb.sh --rollback $backup)"
say "done: $(dpkg-query -W -f '${Package} ${Version}  ' sfcli sfcd sfc-web-image 2>/dev/null)"
say "backup kept at $backup; delete it once the node is fine"
