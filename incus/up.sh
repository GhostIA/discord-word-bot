#!/bin/sh
# Creates the bot's Incus container from the image files in bin/incus, replacing
# an earlier one. The counts are in a storage volume, which is kept.
#
# Usage: up.sh NAME IMAGE_DIR
#
# Settings come from the same DISCORD_COUNTER_* variables that the bot reads.
# INCUS_POOL names the storage pool for the counts; the default is "default".
set -eu

name=$1 images=$2
pool=${INCUS_POOL:-default}
volume=$name-data

: "${DISCORD_COUNTER_TOKEN:?set it to your bot token}"
: "${DISCORD_COUNTER_WORD:?set it to the word to count}"

# quote prints its argument as a YAML string.
quote() {
	printf "'%s'" "$(printf %s "$1" | sed "s/'/''/g")"
}

# Ask the server, which may be a different machine from this one.
arch=$(incus info | awk '/^ *architectures:/ {getline; print $2; exit}')
image=$images/discord-counter-incus-$arch.tar.gz
if [ ! -f "$image" ]; then
	echo "No image for $arch: $image does not exist" >&2
	exit 1
fi

# Never replace a container or image that this script did not create.
if incus config show "$name" >/dev/null 2>&1; then
	if [ "$(incus config get "$name" user.discord-counter)" != managed ]; then
		echo "An instance called $name already exists and is not this bot. Choose another name with INCUS_NAME." >&2
		exit 1
	fi
	exists=1
else
	exists=
fi
if incus image alias list --format csv | cut -d, -f1 | grep -qx "$name"; then
	if [ "$(incus image get-property "$name" name)" != discord-counter ]; then
		echo "An image called $name already exists and is not this bot. Choose another name with INCUS_NAME." >&2
		exit 1
	fi
	old_image=1
else
	old_image=
fi

incus storage volume show "$pool" "$volume" >/dev/null 2>&1 ||
	incus storage volume create "$pool" "$volume"

[ -z "$old_image" ] || incus image delete "$name"
incus image import "$image" --alias "$name"

if [ -n "$exists" ]; then
	incus stop "$name" 2>/dev/null || true
	incus delete --force "$name"
fi

# The settings go through standard input, so that the token does not appear in
# the process list.
incus launch "$name" "$name" <<EOF
config:
  user.discord-counter: managed
  environment.DISCORD_COUNTER_TOKEN: $(quote "$DISCORD_COUNTER_TOKEN")
  environment.DISCORD_COUNTER_WORD: $(quote "$DISCORD_COUNTER_WORD")
  environment.DISCORD_COUNTER_LOG_LEVEL: $(quote "${DISCORD_COUNTER_LOG_LEVEL:-}")
  environment.DISCORD_COUNTER_LEADERBOARD_SIZE: $(quote "${DISCORD_COUNTER_LEADERBOARD_SIZE:-}")
devices:
  data:
    type: disk
    pool: $pool
    source: $volume
    path: /data
EOF
