#!/bin/sh
# Builds cli/assets/guest.erofs with Docker from the Dockerfile beside this
# script, and records its SHA-256 in cli/assets/guest.erofs.sha256. Run it
# from anywhere; its arguments go to docker buildx build, such as --no-cache.
# Docker must run arm64 Linux programs: natively on Apple silicon and ARM64
# Linux, through its emulation elsewhere.
set -eu
umask 022
cd "$(dirname -- "$0")"
assets=$(cd ../../cli/assets && pwd)

out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT
docker buildx build --target image --output "type=local,dest=$out" "$@" .
mv -- "$out/guest.erofs" "$assets/guest.erofs"

cd "$assets"
if command -v sha256sum >/dev/null; then sha256sum guest.erofs; else shasum -a 256 guest.erofs; fi >guest.erofs.sha256
cat guest.erofs.sha256
