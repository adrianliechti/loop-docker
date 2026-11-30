#!/bin/sh
# Builds cli/assets/guest.erofs, the root file system of the Roomette guest:
# Alpine with bash, curl and GNU tar, plus BuildKit and crun. Run it as root
# in a linux/arm64 debian:trixie-slim container with the output directory
# mounted at /out, as `task guest:build` does. Debian is only the build host.
# Its mkfs.erofs compresses with zstd, which Alpine's package cannot.
set -eu

alpine=3.24.4
alpine_sha256=4b14c18f7e90a063b61462ea1462a5732c154bf6adad594974fe6487cd98a8de
buildkit=0.32.2
buildkit_sha256=9e8f46bf309ec0ab262967be5538a4dbe06be756a82621f98253933bac5dcf92
crun=1.31
crun_sha256=2fd023c8a110edd31a2eb2617a3d7633d2615364938250c89cb13fffd9f0ed38

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends binutils ca-certificates curl erofs-utils >/dev/null

work=$(mktemp -d)
root=$work/root
fetch() {
    echo "Downloading $2" >&2
    curl -fsSL --retry 3 -o "$work/$1" "$2"
    echo "$3  $work/$1" | sha256sum -c - >/dev/null
}
fetch alpine.tgz "https://dl-cdn.alpinelinux.org/alpine/v${alpine%.*}/releases/aarch64/alpine-minirootfs-$alpine-aarch64.tar.gz" "$alpine_sha256"
fetch buildkit.tgz "https://github.com/moby/buildkit/releases/download/v$buildkit/buildkit-v$buildkit.linux-arm64.tar.gz" "$buildkit_sha256"
fetch crun "https://github.com/containers/crun/releases/download/$crun/crun-$crun-linux-arm64-disable-systemd" "$crun_sha256"

mkdir "$root"
tar -xzf "$work/alpine.tgz" -C "$root"
# The guest scripts need bash for /dev/tcp, curl for the credential helper
# and GNU tar to unpack image file systems. apk checks the packages against
# the keys in the minirootfs.
cp /etc/resolv.conf "$root/etc/resolv.conf"
mknod -m 666 "$root/dev/null" c 1 3
chroot "$root" /sbin/apk add --no-cache bash curl tar
# apk's log holds the time of the build, the only thing that would differ
# between two images of the same packages.
rm "$root/etc/resolv.conf" "$root/dev/null" "$root/var/log/apk.log"

# The release binaries are static. Symbols and debug information are a third of
# their size and of no use in the guest.
bin=$root/usr/local/bin
tar -xzf "$work/buildkit.tgz" -C "$bin" --strip-components=1 bin/buildkitd bin/buildctl bin/buildkit-qemu-x86_64
install -m 755 "$work/crun" "$bin/crun"
strip --strip-all "$bin/buildkitd" "$bin/buildctl" "$bin/buildkit-qemu-x86_64"

# The kernel's /init mounts the disk labelled kwroot. It keeps changes to
# the root on the data disk under the name in kw-distro, and notes there
# when kw-image changes.
echo loop >"$root/usr/lib/kw-distro"
echo "alpine-$alpine-buildkit-$buildkit-crun-$crun" >"$root/usr/lib/kw-image"

echo "Compressing the image" >&2
# Level 19 with 1 MiB clusters gives the smallest image, 8 percent below
# level 15, and takes three times as long to build. A guest starts no slower
# from it. The fixed time and UUID make the image depend on its files alone.
mkfs.erofs -zzstd,level=19 -C1048576 -Efragments,dedupe -L kwroot \
    -T 1767225600 -U 6c6f6f70-646f-636b-6572-677565737400 "$work/guest.erofs" "$root" >/dev/null
cp "$work/guest.erofs" /out/guest.erofs.tmp
mv /out/guest.erofs.tmp /out/guest.erofs
ls -l /out/guest.erofs
