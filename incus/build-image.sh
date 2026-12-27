#!/bin/sh
# Builds an Incus image and a Proxmox VE container template with the same files.
# Runs in the lxc-build stage of the Dockerfile.
#
# Usage: build-image.sh GOARCH BINARY OUTPUT_DIR
set -eu

goarch=$1 binary=$2 out=$3
src=$(dirname "$0")

case $goarch in
amd64) arch=x86_64 ;;
arm64) arch=aarch64 ;;
loong64) arch=loongarch64 ;;
*) arch=$goarch ;;
esac

# The checksum file also selects the Alpine version.
sum=$(grep -- "-$arch.tar.gz\$" "$src/alpine.sha256")
tarball=${sum##* }
version=${tarball#alpine-minirootfs-}
version=${version%%-*}
branch=v${version%.*}

work=$(mktemp -d)
mkdir "$work/rootfs"
cd "$work"
wget -q "https://dl-cdn.alpinelinux.org/alpine/$branch/releases/$arch/$tarball"
echo "$sum" | sha256sum -c -
tar -xzf "$tarball" -C rootfs
rm "$tarball"

cp -R "$src/rootfs/." rootfs/
install -m 755 "$binary" rootfs/usr/local/bin/discord-counter
echo 'discord-counter:x:65532:65532::/nonexistent:/sbin/nologin' >>rootfs/etc/passwd
echo 'discord-counter:x:65532:' >>rootfs/etc/group

now=$(date +%s)
cat >metadata.yaml <<EOF
architecture: $arch
creation_date: $now
properties:
  architecture: $arch
  description: Discord word counter bot
  name: discord-counter
  os: Alpine
  release: "$version"
EOF

mkdir -p "$out/incus" "$out/proxmox"
tar -czf "$out/incus/discord-counter-incus-$arch.tar.gz" metadata.yaml rootfs
# Proxmox expects the root file system at the top level. GOARCH matches Debian's
# architecture names, except for ppc64le, which Proxmox does not support.
tar -czf "$out/proxmox/discord-counter-proxmox-$goarch.tar.gz" -C rootfs .
