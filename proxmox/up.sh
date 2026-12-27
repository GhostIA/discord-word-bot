#!/bin/sh
# Creates the bot's Proxmox VE container, or updates the bot and its settings in
# an existing one, which keeps the counts. Run it as root on the Proxmox host,
# from the directory that "make proxmox-build" filled.
#
# Usage: up.sh CTID
#
# Settings come from the same DISCORD_COUNTER_* variables that the bot reads.
# PROXMOX_STORAGE names the storage for the container's disk; the default is
# "local-lvm". PROXMOX_BRIDGE names the network bridge; the default is "vmbr0".
set -eu

id=${1:-}
case $id in
'' | *[!0-9]*)
	echo "Usage: $0 CTID" >&2
	exit 1
	;;
esac
: "${DISCORD_COUNTER_TOKEN:?set it to your bot token}"
: "${DISCORD_COUNTER_WORD:?set it to the word to count}"

arch=$(dpkg --print-architecture)
image=$(cd "$(dirname "$0")" && pwd)/discord-counter-proxmox-$arch.tar.gz
if [ ! -f "$image" ]; then
	echo "No image for $arch: $image does not exist" >&2
	exit 1
fi

# mktemp makes the directory private. Do not set a umask: pct would inherit it and
# could make the container's root directory unreadable to the bot.
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

# setting prints a line of container configuration that sets a variable.
setting() {
	case $2 in
	*[[:cntrl:]]*)
		echo "$1 must not contain line breaks or other control characters" >&2
		exit 1
		;;
	esac
	[ -z "$2" ] || printf 'lxc.environment: %s=%s\n' "$1" "$2"
}
{
	setting DISCORD_COUNTER_TOKEN "$DISCORD_COUNTER_TOKEN"
	setting DISCORD_COUNTER_WORD "$DISCORD_COUNTER_WORD"
	setting DISCORD_COUNTER_LOG_LEVEL "${DISCORD_COUNTER_LOG_LEVEL:-}"
	setting DISCORD_COUNTER_LEADERBOARD_SIZE "${DISCORD_COUNTER_LEADERBOARD_SIZE:-}"
} >"$work/settings"

# Never change a container that this script did not create.
config=/etc/pve/lxc/$id.conf
if [ -e "$config" ]; then
	if ! grep -q '^lxc\.environment: DISCORD_COUNTER_TOKEN=' "$config"; then
		echo "Container $id already exists and is not this bot. Choose another ID." >&2
		exit 1
	fi
	exists=1
else
	exists=
	# Proxmox uses Debian's architecture names, except for this one.
	case $arch in
	loong64) pve_arch=loongarch64 ;;
	*) pve_arch=$arch ;;
	esac
	# The image sets up its own network and has no logins. "unmanaged" stops
	# Proxmox from changing its files.
	pct create "$id" "$image" \
		--arch "$pve_arch" \
		--ostype unmanaged \
		--unprivileged 1 \
		--hostname discord-counter \
		--cores 1 \
		--memory 256 \
		--swap 0 \
		--rootfs "${PROXMOX_STORAGE:-local-lvm}:1" \
		--net0 "name=eth0,bridge=${PROXMOX_BRIDGE:-vmbr0},ip=dhcp" \
		--onboot 1
fi

# Replace the settings. They must come before the first [section], which starts
# the pending changes or a snapshot. pct has no option for them, and would show
# the token in the process list.
awk -v settings="$work/settings" '
	function add(line) {
		while ((getline line < settings) > 0) print line
		added = 1
	}
	/^\[/ && !added { add(); print "" }
	!added && /^lxc\.environment: DISCORD_COUNTER_/ { next }
	{ print }
	END { if (!added) add() }
' "$config" >"$work/config"
cat "$work/config" >"$config"

if [ -z "$exists" ]; then
	pct start "$id"
else
	[ "$(pct status "$id")" = "status: running" ] || pct start "$id"
	# Replace only the files that the image adds to Alpine.
	pct exec "$id" -- tar -xzf - -C / ./etc/inittab ./usr/local <"$image"
	pct reboot "$id"
fi
echo "The bot is running in container $id."
